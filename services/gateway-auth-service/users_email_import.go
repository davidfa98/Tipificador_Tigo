package main

import (
	"log/slog"
	"net/http"

	"github.com/jackc/pgx/v5"

	"github.com/davidfa98/Tipificador_Tigo/services/shared/auth"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/db"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/governance"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/httpx"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/pii"
)

// Carga de correos en bloque.
//
// Quien administra a todos los usuarios (el Administrador, el Líder y el Back
// de Accesos) pega la cédula y el correo de muchos usuarios a la vez. Sirve
// después de una carga masiva hecha por SQL: el correo va cifrado con
// DATA_ENCRYPTION_KEY, que la base no conoce, así que solo el servicio lo
// puede escribir.
//
// Reglas:
//
//   - Solo completa correos vacíos. A quien ya tiene correo no se lo cambia:
//     eso sigue siendo Usuarios > Editar, de a uno. Así una carga no puede
//     desviar a otra dirección los enlaces de contraseña de nadie.
//   - Solo alcanza a los usuarios de los roles que administra quien carga
//     (auth.CanManageRole). Los demás se reportan igual que una cédula que no
//     existe, para no revelar de quién es.
//   - Un correo es de una sola persona: si ya lo tiene otro usuario, o la carga
//     lo repite para cédulas distintas, esa fila no se aplica.
//   - dry_run revisa todo y responde lo mismo sin guardar nada: la pantalla lo
//     usa para mostrar qué va a pasar antes de confirmar.
//   - Se aplican las filas válidas y se reporta cada una de las demás.

// emailImportMaxRows es el máximo de filas por carga. Cabe de sobra en el
// límite de 1 MB del cuerpo de la petición.
const emailImportMaxRows = 3000

// Resultado de cada fila.
const (
	emailImportOK          = "ok"
	emailImportUnchanged   = "unchanged"
	emailImportHasOther    = "has_other"
	emailImportBadCedula   = "invalid_username"
	emailImportBadEmail    = "invalid_email"
	emailImportNotFound    = "not_found"
	emailImportTaken       = "email_taken"
	emailImportDupEmail    = "duplicate_email"
	emailImportDupUsername = "duplicate_username"
	emailImportRepeated    = "repeated_row"
)

var emailImportMessages = map[string]string{
	emailImportUnchanged:   "Ya tenía este mismo correo.",
	emailImportHasOther:    "Ya tiene otro correo y no se cambió. Si hay que cambiarlo, hazlo desde Editar.",
	emailImportBadCedula:   governance.CedulaRuleMessage,
	emailImportBadEmail:    emailRuleMessage,
	emailImportNotFound:    "No hay un usuario que administres con esta cédula.",
	emailImportTaken:       "Otro usuario ya tiene este correo.",
	emailImportDupEmail:    "Este correo viene para varias cédulas en la carga: no se sabe de quién es.",
	emailImportDupUsername: "Esta cédula viene varias veces con correos distintos.",
	emailImportRepeated:    "Fila repetida: la misma cédula con el mismo correo ya viene antes en la carga.",
}

type emailImportRow struct {
	Username string `json:"username"`
	Email    string `json:"email"`
}

type emailImportResult struct {
	Row      int    `json:"row"`
	Username string `json:"username"`
	Email    string `json:"email"`
	Status   string `json:"status"`
	Message  string `json:"message"`
}

// handleImportEmails completa en bloque el correo de los usuarios que no lo
// tienen. Responde cuántas filas quedan (o quedarían, con dry_run) aplicadas,
// el conteo por resultado y el detalle de cada fila que no se aplica.
func (a *app) handleImportEmails(w http.ResponseWriter, r *http.Request) {
	c := auth.From(r.Context())
	if !auth.ManagesAllUsers(c.Role) {
		httpx.Error(w, http.StatusForbidden, "forbidden", onlyAccessTeamEdits)
		return
	}
	var in struct {
		Rows   []emailImportRow `json:"rows"`
		DryRun bool             `json:"dry_run"`
	}
	if !httpx.Decode(w, r, &in) {
		return
	}
	if len(in.Rows) == 0 {
		httpx.FieldErrors(w, map[string]string{"rows": "Pega al menos una fila con la cédula y el correo."})
		return
	}
	if len(in.Rows) > emailImportMaxRows {
		httpx.FieldErrors(w, map[string]string{"rows": "Carga como máximo 3000 filas a la vez."})
		return
	}

	// 1. Normaliza y valida cada fila, como al crear un usuario.
	type row struct {
		emailImportResult
		hash string
	}
	rows := make([]row, len(in.Rows))
	emailsByCedula := map[string]map[string]bool{}
	cedulasByEmail := map[string]map[string]bool{}
	for i, raw := range in.Rows {
		cedula := governance.NormalizeUsername(raw.Username)
		email := governance.NormalizeEmail(raw.Email)
		rows[i] = row{emailImportResult: emailImportResult{Row: i + 1, Username: cedula, Email: email}}
		switch {
		case !governance.ValidCedula(cedula):
			rows[i].Status = emailImportBadCedula
			continue
		case !governance.ValidEmail(email):
			rows[i].Status = emailImportBadEmail
			continue
		}
		rows[i].hash = a.cipher.Index(pii.Email, email)
		if emailsByCedula[cedula] == nil {
			emailsByCedula[cedula] = map[string]bool{}
		}
		emailsByCedula[cedula][rows[i].hash] = true
		if cedulasByEmail[rows[i].hash] == nil {
			cedulasByEmail[rows[i].hash] = map[string]bool{}
		}
		cedulasByEmail[rows[i].hash][cedula] = true
	}

	// 2. Repetidos dentro de la carga. La misma cédula con el mismo correo dos
	// veces cuenta una sola vez.
	seen := map[string]bool{}
	var cedulas, hashes []string
	for i := range rows {
		if rows[i].Status != "" {
			continue
		}
		switch {
		case len(emailsByCedula[rows[i].Username]) > 1:
			rows[i].Status = emailImportDupUsername
		case len(cedulasByEmail[rows[i].hash]) > 1:
			rows[i].Status = emailImportDupEmail
		case seen[rows[i].Username]:
			rows[i].Status = emailImportRepeated
		default:
			seen[rows[i].Username] = true
			cedulas = append(cedulas, rows[i].Username)
			hashes = append(hashes, rows[i].hash)
		}
	}

	// 3. Los usuarios de esas cédulas y quién tiene ya esos correos.
	type target struct {
		id        int64
		role      string
		emailHash *string
	}
	targets := map[string]target{}
	owners := map[string]string{} // huella del correo -> cédula de quien lo tiene
	if len(cedulas) > 0 {
		dbRows, err := a.pool.Query(r.Context(), `
			SELECT id, username, role, email_hash FROM users WHERE username = ANY($1::text[])`, cedulas)
		if err != nil {
			httpx.Internal(w, r, err)
			return
		}
		for dbRows.Next() {
			var t target
			var username string
			if err := dbRows.Scan(&t.id, &username, &t.role, &t.emailHash); err != nil {
				dbRows.Close()
				httpx.Internal(w, r, err)
				return
			}
			targets[username] = t
		}
		dbRows.Close()
		if err := dbRows.Err(); err != nil {
			httpx.Internal(w, r, err)
			return
		}
		dbRows, err = a.pool.Query(r.Context(), `
			SELECT email_hash, username FROM users WHERE email_hash = ANY($1::text[])`, hashes)
		if err != nil {
			httpx.Internal(w, r, err)
			return
		}
		for dbRows.Next() {
			var hash, username string
			if err := dbRows.Scan(&hash, &username); err != nil {
				dbRows.Close()
				httpx.Internal(w, r, err)
				return
			}
			owners[hash] = username
		}
		dbRows.Close()
		if err := dbRows.Err(); err != nil {
			httpx.Internal(w, r, err)
			return
		}
	}

	// 4. Resultado de cada fila.
	var ids []int64
	var ready []int
	for i := range rows {
		if rows[i].Status != "" {
			continue
		}
		t, ok := targets[rows[i].Username]
		switch {
		case !ok || t.id == c.UserID || !auth.CanManageRole(c.Role, t.role):
			rows[i].Status = emailImportNotFound
		case t.emailHash != nil && *t.emailHash == rows[i].hash:
			rows[i].Status = emailImportUnchanged
		case t.emailHash != nil:
			rows[i].Status = emailImportHasOther
		case owners[rows[i].hash] != "":
			rows[i].Status = emailImportTaken
		default:
			rows[i].Status = emailImportOK
			ids = append(ids, t.id)
			ready = append(ready, i)
		}
	}

	// 5. Guarda los correos listos, cifrados, en una sola sentencia. Solo
	// escribe donde el correo sigue vacío: si alguien lo puso mientras tanto,
	// esa fila queda como "ya tiene otro correo".
	if !in.DryRun && len(ready) > 0 {
		encrypted := make([]string, len(ready))
		readyHashes := make([]string, len(ready))
		for k, i := range ready {
			enc, err := a.cipher.Encrypt(pii.Email, rows[i].Email)
			if err != nil {
				httpx.Internal(w, r, err)
				return
			}
			encrypted[k] = enc
			readyHashes[k] = rows[i].hash
		}
		dbRows, err := a.pool.Query(r.Context(), `
			UPDATE users AS u
			   SET email = v.email, email_hash = v.email_hash
			  FROM unnest($1::bigint[], $2::text[], $3::text[]) AS v (id, email, email_hash)
			 WHERE u.id = v.id AND u.email IS NULL
			RETURNING u.id`, ids, encrypted, readyHashes)
		if err != nil {
			httpx.Internal(w, r, err)
			return
		}
		updated, err := pgx.CollectRows(dbRows, pgx.RowTo[int64])
		if _, dup := db.IsUniqueViolation(err); dup {
			httpx.Error(w, http.StatusConflict, "conflict",
				"Otro usuario quedó con uno de estos correos mientras se cargaban. Vuelve a revisar la carga.")
			return
		}
		if err != nil {
			httpx.Internal(w, r, err)
			return
		}
		done := make(map[int64]bool, len(updated))
		for _, id := range updated {
			done[id] = true
		}
		for k, i := range ready {
			if !done[ids[k]] {
				rows[i].Status = emailImportHasOther
			}
		}
	}

	counts := map[string]int{}
	issues := []emailImportResult{}
	for _, row := range rows {
		counts[row.Status]++
		if row.Status != emailImportOK {
			row.Message = emailImportMessages[row.Status]
			issues = append(issues, row.emailImportResult)
		}
	}
	if !in.DryRun {
		slog.Info("carga de correos de usuarios", "por", c.UserID, "filas", len(rows), "aplicadas", counts[emailImportOK])
	}
	httpx.JSON(w, http.StatusOK, map[string]any{
		"dry_run": in.DryRun,
		"total":   len(rows),
		"applied": counts[emailImportOK],
		"counts":  counts,
		"issues":  issues,
	})
}
