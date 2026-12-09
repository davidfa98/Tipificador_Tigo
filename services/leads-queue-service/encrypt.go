package main

import (
	"context"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/davidfa98/Tipificador_Tigo/services/shared/db"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/pii"
)

// Cifrado de lo que ya estaba guardado. Las solicitudes registradas por esta
// versión nacen cifradas. Las que existían antes, las que registre la versión
// anterior mientras termina un despliegue y las que alguien inserte a mano en
// la base quedan en claro y sin huella: este proceso las encuentra
// (numero_documento_hash IS NULL), las cifra y les calcula la huella.
//
// Es seguro con varias instancias del servicio (FOR UPDATE SKIP LOCKED) y se
// puede interrumpir en cualquier momento: lo que falte se retoma después.
const (
	encryptBatch = 200
	encryptEvery = time.Minute
)

type pendingRow struct {
	id                   int64
	documento, contacto1 string
	contacto2            *string
	qr                   string
}

// encryptBatchAfter cifra hasta encryptBatch solicitudes pendientes con id
// mayor que afterID. Devuelve cuántas revisó, cuántas quedaron sin huella de
// documento por chocar con la regla de duplicados y el último id revisado.
func (a *app) encryptBatchAfter(ctx context.Context, afterID int64) (seen, conflicts int, lastID int64, err error) {
	lastID = afterID
	err = db.InTx(ctx, a.pool, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT id, numero_documento, numero_contacto_1, numero_contacto_2, numero_qr
			  FROM solicitudes_cancelacion
			 WHERE numero_documento_hash IS NULL AND id > $1::bigint
			 ORDER BY id
			 LIMIT $2::int
			   FOR UPDATE SKIP LOCKED`, afterID, encryptBatch)
		if err != nil {
			return err
		}
		var batch []pendingRow
		for rows.Next() {
			var p pendingRow
			if err := rows.Scan(&p.id, &p.documento, &p.contacto1, &p.contacto2, &p.qr); err != nil {
				rows.Close()
				return err
			}
			batch = append(batch, p)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		for _, p := range batch {
			seen++
			lastID = p.id
			conflict, err := a.encryptRow(ctx, tx, p)
			if err != nil {
				return err
			}
			if conflict {
				conflicts++
			}
		}
		return nil
	})
	return seen, conflicts, lastID, err
}

// encryptRow cifra una solicitud. Los valores que ya están cifrados se
// conservan y solo se les calcula la huella. Devuelve true si la huella del
// documento no se pudo guardar porque el cliente tiene otra solicitud abierta
// (un duplicado anterior a la regla): la fila queda cifrada igual, y la huella
// se completa sola cuando una de las dos se cierre.
func (a *app) encryptRow(ctx context.Context, tx pgx.Tx, p pendingRow) (bool, error) {
	// Decrypt devuelve tal cual lo que todavía está en claro.
	documento, err := a.cipher.Decrypt(pii.Document, p.documento)
	if err != nil {
		return false, err
	}
	contacto1, err := a.cipher.Decrypt(pii.Phone, p.contacto1)
	if err != nil {
		return false, err
	}
	contacto2, err := a.cipher.DecryptPtr(pii.Phone, p.contacto2)
	if err != nil {
		return false, err
	}
	qr, err := a.cipher.Decrypt(pii.Phone, p.qr)
	if err != nil {
		return false, err
	}
	data, err := a.protect(documento, contacto1, contacto2, qr)
	if err != nil {
		return false, err
	}
	// Lo que ya estaba cifrado no se vuelve a cifrar.
	if pii.IsEncrypted(p.documento) {
		data.documento = p.documento
	}
	if pii.IsEncrypted(p.contacto1) {
		data.contacto1 = p.contacto1
	}
	if p.contacto2 != nil && pii.IsEncrypted(*p.contacto2) {
		data.contacto2 = p.contacto2
	}
	if pii.IsEncrypted(p.qr) {
		data.qr = p.qr
	}

	const update = `
		UPDATE solicitudes_cancelacion
		   SET numero_documento = $2, numero_documento_hash = $3,
		       numero_contacto_1 = $4, numero_contacto_1_hash = $5,
		       numero_contacto_2 = $6, numero_contacto_2_hash = $7,
		       numero_qr = $8, numero_qr_hash = $9
		 WHERE id = $1::bigint`
	// Punto de guardado: si la huella choca con la regla de duplicados solo se
	// deshace esta fila, no el lote.
	sp, err := tx.Begin(ctx)
	if err != nil {
		return false, err
	}
	_, err = sp.Exec(ctx, update, p.id, data.documento, data.documentoHash, data.contacto1, data.contacto1Hash,
		data.contacto2, data.contacto2Hash, data.qr, data.qrHash)
	if err == nil {
		return false, sp.Commit(ctx)
	}
	if rbErr := sp.Rollback(ctx); rbErr != nil {
		return false, rbErr
	}
	if !isDuplicateViolation(err) {
		return false, err
	}
	_, err = tx.Exec(ctx, update, p.id, data.documento, nil, data.contacto1, data.contacto1Hash,
		data.contacto2, data.contacto2Hash, data.qr, data.qrHash)
	return true, err
}

// encryptPending recorre una vez todas las solicitudes pendientes de cifrar.
func (a *app) encryptPending(ctx context.Context) (encrypted, conflicts int, err error) {
	var afterID int64
	for ctx.Err() == nil {
		runCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		seen, conf, last, err := a.encryptBatchAfter(runCtx, afterID)
		cancel()
		if err != nil {
			return encrypted, conflicts, err
		}
		encrypted += seen - conf
		conflicts += conf
		if seen < encryptBatch {
			break
		}
		afterID = last
	}
	return encrypted, conflicts, ctx.Err()
}

func (a *app) encryptPendingLoop(ctx context.Context) {
	t := time.NewTicker(encryptEvery)
	defer t.Stop()
	warned := -1
	for {
		encrypted, conflicts, err := a.encryptPending(ctx)
		switch {
		case err != nil && ctx.Err() == nil:
			slog.Error("cifrado de solicitudes pendientes", "err", err)
		case encrypted > 0:
			slog.Info("solicitudes cifradas", "cantidad", encrypted)
			a.queueCache.Clear()
		}
		// Se avisa una vez por cada cambio en la cantidad, no cada minuto.
		if err == nil && conflicts != warned {
			if conflicts > 0 {
				slog.Warn("solicitudes cifradas pero sin huella de documento: el cliente tiene más de una solicitud abierta; se completa sola al cerrar las repetidas",
					"cantidad", conflicts)
			}
			warned = conflicts
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
