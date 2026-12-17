package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/davidfa98/Tipificador_Tigo/services/shared/auth"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/db"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/httpx"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/pii"
)

// Bandeja de la mesa de ayuda.
//
// Los casos que llegan por el formulario del ingreso (mesa_ayuda.go) se
// atienden en Usuarios > Mesa de ayuda. La tienen quienes administran
// usuarios: el Administrador, el Líder y el Back de Accesos (módulo
// Usuarios). Es sencilla a propósito:
//
//   - Se consulta solo al abrirla o al pulsar Actualizar: nadie la está
//     preguntando cada pocos segundos.
//   - Cada caso trae la cuenta de esa cédula, si existe, para confirmar la
//     identidad antes de tocar nada. De una cuenta que quien atiende no
//     administra solo se dice el rol.
//   - Atender pone el caso EN_PROCESO a nombre de quien lo toma, para que los
//     demás lo vean. Si ya lo tiene otra persona responde 409.
//   - Desde el caso se restablece la contraseña (eso también quita el
//     bloqueo) o se reinicia la verificación en dos pasos. Solo de una cuenta
//     activa que quien atiende administra (auth.CanManageRole), nunca la
//     propia y solo con el caso abierto. Así el Back de Accesos puede
//     reiniciar la verificación de supervisores y asesores, pero solo cuando
//     la persona la pidió por la mesa de ayuda.
//   - Cerrar (RESUELTO o DESCARTADO) pide una nota, que le llega a la persona
//     en el aviso de cierre (mesa_ayuda_correo.go). Restablecer, reiniciar y
//     cerrar los puede hacer cualquiera de ellos aunque otra persona tenga el
//     caso, para que nunca quede atascado.
//   - Un caso cerrado no se reabre. Si la persona vuelve a escribir con el
//     mismo motivo, entra como caso nuevo.
const (
	helpDeskEstadoAbierto    = "ABIERTO"
	helpDeskEstadoEnProceso  = "EN_PROCESO"
	helpDeskEstadoResuelto   = "RESUELTO"
	helpDeskEstadoDescartado = "DESCARTADO"

	helpDeskNoteMin       = 5
	helpDeskNoteMax       = 500
	helpDeskPageDefault   = 20
	helpDeskPageSizeMax   = 50
	helpDeskFiltroAbierto = "abiertos"
	helpDeskFiltroCerrado = "cerrados"
)

var (
	helpDeskOpen   = []string{helpDeskEstadoAbierto, helpDeskEstadoEnProceso}
	helpDeskClosed = []string{helpDeskEstadoResuelto, helpDeskEstadoDescartado}
)

// helpDeskCaseView es un caso tal como lo ve quien atiende.
type helpDeskCaseView struct {
	ID              int64      `json:"id"`
	Motivo          string     `json:"motivo"`
	MotivoLabel     string     `json:"motivo_label"`
	Cedula          string     `json:"cedula"`
	Nombre          string     `json:"nombre"`
	Telefono        string     `json:"telefono"`
	Detalle         *string    `json:"detalle"`
	Estado          string     `json:"estado"`
	Reintentos      int        `json:"reintentos"`
	UltimoIntentoAt *time.Time `json:"ultimo_intento_at"`
	CreatedAt       time.Time  `json:"created_at"`
	// AtendidoPor: quien lo tomó o lo cerró.
	AtendidoPorID *int64     `json:"atendido_por_id"`
	AtendidoPor   *string    `json:"atendido_por"`
	AtendidoAt    *time.Time `json:"atendido_at"`
	Nota          *string    `json:"nota"`
	// Correo: al que llegan los avisos del caso. null en los casos anteriores
	// a los avisos.
	Correo *string `json:"correo"`
	// Avisos: los correos del caso (recibido y cierre) y cómo van.
	Avisos []helpDeskNotice `json:"avisos"`
	// Cuenta: el usuario cuya cédula es la del caso. null si no hay ninguno.
	Cuenta *helpDeskAccount `json:"cuenta"`
}

// helpDeskNotice es un aviso por correo de un caso.
type helpDeskNotice struct {
	Tipo      string     `json:"tipo"`
	Estado    string     `json:"estado"`
	EnviadoAt *time.Time `json:"enviado_at"`
	Error     *string    `json:"error"`
}

// helpDeskAccount es la cuenta de la cédula del caso. Si quien atiende no la
// administra, solo lleva el rol y administrable en false.
type helpDeskAccount struct {
	Administrable bool       `json:"administrable"`
	Role          string     `json:"role"`
	ID            *int64     `json:"id,omitempty"`
	FullName      *string    `json:"full_name,omitempty"`
	Tienda        *string    `json:"tienda,omitempty"`
	Regional      *string    `json:"regional,omitempty"`
	Entidad       *string    `json:"entidad,omitempty"`
	IsActive      *bool      `json:"is_active,omitempty"`
	Locked        *bool      `json:"locked,omitempty"`
	MustChange    *bool      `json:"must_change_password,omitempty"`
	MFARequired   *bool      `json:"mfa_required,omitempty"`
	MFAEnrolled   *bool      `json:"mfa_enrolled,omitempty"`
	LastLoginAt   *time.Time `json:"last_login_at,omitempty"`
}

// helpDeskAccountRow son las columnas de la cuenta, todas opcionales porque
// la cédula puede no tener cuenta.
type helpDeskAccountRow struct {
	ID          *int64
	FullName    *string
	Role        *string
	Tienda      *string
	Regional    *string
	Entidad     *string
	IsActive    *bool
	Locked      *bool
	MustChange  *bool
	MFAEnrolled *bool
	MFARequired *bool
	LastLoginAt *time.Time
}

// helpDeskCaseSelect lee los casos con quien los atiende y la cuenta de la
// cédula. $1 son los roles que exigen la verificación por defecto.
var helpDeskCaseSelect = `
SELECT c.id, c.motivo, c.cedula, c.nombre, c.telefono_contacto, c.detalle, c.estado, c.reintentos,
       c.ultimo_intento_at, c.created_at, c.atendido_por_user_id, ap.full_name, c.atendido_at, c.nota_atencion,
       u.id, u.full_name, u.role, t.label, r.label, e.label, u.is_active,
       (u.locked_until IS NOT NULL AND u.locked_until > now()), u.must_change_password,
       u.mfa_enrolled_at IS NOT NULL, ` + mfaRequiredExpr("$1") + `, u.last_login_at,
       c.correo,
       (SELECT coalesce(json_agg(json_build_object('tipo', m.tipo, 'estado', m.estado,
                                                   'enviado_at', m.enviado_at, 'error', m.error)
                                 ORDER BY m.id), '[]')
          FROM mesa_ayuda_correos m WHERE m.caso_id = c.id)
  FROM mesa_ayuda_casos c
  LEFT JOIN users ap ON ap.id = c.atendido_por_user_id
  LEFT JOIN users u ON u.username = c.cedula
  LEFT JOIN mfa_role_settings s ON s.role = u.role
  LEFT JOIN catalog_items t ON t.id = u.tienda_id
  LEFT JOIN catalog_items r ON r.id = t.parent_id
  LEFT JOIN catalog_items e ON e.id = u.entidad_id `

// scanHelpDeskCase lee un caso y descifra su celular y su correo.
func (a *app) scanHelpDeskCase(row pgx.Row) (helpDeskCaseView, helpDeskAccountRow, error) {
	var v helpDeskCaseView
	var u helpDeskAccountRow
	err := row.Scan(&v.ID, &v.Motivo, &v.Cedula, &v.Nombre, &v.Telefono, &v.Detalle, &v.Estado, &v.Reintentos,
		&v.UltimoIntentoAt, &v.CreatedAt, &v.AtendidoPorID, &v.AtendidoPor, &v.AtendidoAt, &v.Nota,
		&u.ID, &u.FullName, &u.Role, &u.Tienda, &u.Regional, &u.Entidad, &u.IsActive,
		&u.Locked, &u.MustChange, &u.MFAEnrolled, &u.MFARequired, &u.LastLoginAt, &v.Correo, &v.Avisos)
	if err != nil {
		return v, u, err
	}
	// Los casos anteriores al cifrado tienen el celular en claro: Decrypt
	// los devuelve tal cual.
	if v.Telefono, err = a.cipher.Decrypt(pii.Phone, v.Telefono); err != nil {
		return v, u, err
	}
	v.Correo, err = a.cipher.DecryptPtr(pii.Email, v.Correo)
	return v, u, err
}

// canAttend dice si quien atiende puede cambiar la cuenta: la administra y no
// es la suya.
func canAttend(c *auth.Claims, u helpDeskAccountRow) bool {
	return u.ID != nil && u.Role != nil && *u.ID != c.UserID && auth.CanManageRole(c.Role, *u.Role)
}

// presentHelpDeskCase completa lo que ve quien atiende: el texto del motivo y la cuenta,
// con todos sus datos solo si la administra.
func presentHelpDeskCase(c *auth.Claims, v helpDeskCaseView, u helpDeskAccountRow, labels map[string]string) helpDeskCaseView {
	v.MotivoLabel = v.Motivo
	if label, ok := labels[v.Motivo]; ok {
		v.MotivoLabel = label
	}
	if u.ID == nil || u.Role == nil {
		return v
	}
	acc := &helpDeskAccount{Role: *u.Role}
	if canAttend(c, u) {
		acc.Administrable = true
		acc.ID, acc.FullName, acc.Tienda, acc.Regional = u.ID, u.FullName, u.Tienda, u.Regional
		acc.Entidad, acc.IsActive, acc.Locked, acc.MustChange = u.Entidad, u.IsActive, u.Locked, u.MustChange
		acc.MFARequired, acc.MFAEnrolled, acc.LastLoginAt = u.MFARequired, u.MFAEnrolled, u.LastLoginAt
	}
	v.Cuenta = acc
	return v
}

func (a *app) helpDeskLabels() map[string]string {
	labels := map[string]string{}
	for _, m := range a.helpDeskReasons() {
		labels[m.Code] = m.Label
	}
	return labels
}

// routesHelpDeskTray registra las rutas de la bandeja. Piden sesión y el
// módulo Usuarios, igual que administrar usuarios, y además un rol que
// administre usuarios sin límite de entidad (Administrador, Líder o Back de
// Accesos): los casos son de cualquier entidad, así que el Supervisor Call,
// que solo administra a los asesores de la suya, no entra. Van aparte de las
// rutas públicas del formulario (/api/mesa-ayuda/casos), que siguen sin dejar
// leer ni cambiar ningún caso.
func (a *app) routesHelpDeskTray(mux *http.ServeMux) {
	g, u := a.guard, auth.ModuleUsuarios
	tray := func(h http.HandlerFunc) http.Handler {
		return g.RequireModule(u, func(w http.ResponseWriter, r *http.Request) {
			if !auth.ManagesAllUsers(auth.From(r.Context()).Role) {
				httpx.Error(w, http.StatusForbidden, "forbidden", "Tu rol no atiende la mesa de ayuda.")
				return
			}
			h(w, r)
		})
	}
	mux.Handle("GET /api/mesa-ayuda/bandeja", tray(a.handleHelpDeskTray))
	mux.Handle("POST /api/mesa-ayuda/bandeja/{id}/atender", tray(a.handleHelpDeskTake))
	mux.Handle("POST /api/mesa-ayuda/bandeja/{id}/restablecer-contrasena", tray(a.handleHelpDeskResetPassword))
	mux.Handle("POST /api/mesa-ayuda/bandeja/{id}/reiniciar-verificacion", tray(a.handleHelpDeskResetMFA))
	mux.Handle("POST /api/mesa-ayuda/bandeja/{id}/cerrar", tray(a.handleHelpDeskClose))
}

// handleHelpDeskTray entrega una página de casos. estado=abiertos (por
// defecto: ABIERTO y EN_PROCESO, del más antiguo al más reciente, que es el
// orden en que se atienden) o cerrados (RESUELTO y DESCARTADO, los últimos
// cerrados primero). Trae también cuántos casos siguen abiertos.
func (a *app) handleHelpDeskTray(w http.ResponseWriter, r *http.Request) {
	c := auth.From(r.Context())
	ctx := r.Context()
	page := queryInt(r, "page", 1)
	pageSize := min(queryInt(r, "page_size", helpDeskPageDefault), helpDeskPageSizeMax)
	filtro := r.URL.Query().Get("estado")
	estados, order := helpDeskOpen, `c.created_at ASC, c.id ASC`
	switch filtro {
	case "", helpDeskFiltroAbierto:
		filtro = helpDeskFiltroAbierto
	case helpDeskFiltroCerrado:
		estados, order = helpDeskClosed, `c.atendido_at DESC NULLS LAST, c.id DESC`
	default:
		httpx.Error(w, http.StatusBadRequest, "invalid_filter", "El estado debe ser abiertos o cerrados.")
		return
	}

	var total, abiertos int64
	err := a.pool.QueryRow(ctx, `
		SELECT (SELECT count(*) FROM mesa_ayuda_casos WHERE estado = ANY($1::text[])),
		       (SELECT count(*) FROM mesa_ayuda_casos WHERE estado = ANY($2::text[]))`,
		estados, helpDeskOpen).Scan(&total, &abiertos)
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	casos := []helpDeskCaseView{}
	offset := int64(page-1) * int64(pageSize)
	if offset < total {
		rows, err := a.pool.Query(ctx, helpDeskCaseSelect+`
			 WHERE c.estado = ANY($2::text[])
			 ORDER BY `+order+`
			 LIMIT $3::int OFFSET $4::bigint`, mfaDefaultRequired, estados, pageSize, offset)
		if err != nil {
			httpx.Internal(w, r, err)
			return
		}
		defer rows.Close()
		labels := a.helpDeskLabels()
		for rows.Next() {
			v, u, err := a.scanHelpDeskCase(rows)
			if err != nil {
				httpx.Internal(w, r, err)
				return
			}
			casos = append(casos, presentHelpDeskCase(c, v, u, labels))
		}
		if err := rows.Err(); err != nil {
			httpx.Internal(w, r, err)
			return
		}
	}
	httpx.JSON(w, http.StatusOK, map[string]any{
		"casos": casos, "total": total, "abiertos": abiertos,
		"estado": filtro, "page": page, "page_size": pageSize,
		// correo_activo: los avisos por correo se están enviando.
		"correo_activo": a.mailer.enabled(),
	})
}

// loadHelpDeskCase lee un caso. Con lock, lo bloquea hasta el final de tx
// para que nadie lo cierre mientras se atiende.
func (a *app) loadHelpDeskCase(ctx context.Context, q pgx.Tx, id int64, lock bool) (helpDeskCaseView, helpDeskAccountRow, error) {
	sql := helpDeskCaseSelect + `WHERE c.id = $2::bigint`
	if lock {
		sql += ` FOR UPDATE OF c`
	}
	return a.scanHelpDeskCase(q.QueryRow(ctx, sql, mfaDefaultRequired, id))
}

// helpDeskProblem es una respuesta de error de la bandeja.
type helpDeskProblem struct {
	status  int
	code    string
	message string
}

func (p *helpDeskProblem) Error() string { return p.message }

var (
	errHelpDeskNotFound = &helpDeskProblem{http.StatusNotFound, "not_found", "El caso no existe."}
	errHelpDeskClosed   = &helpDeskProblem{http.StatusConflict, "case_closed",
		"El caso ya está cerrado. Si la persona vuelve a escribir, llega como un caso nuevo."}
	errHelpDeskNoAccount = &helpDeskProblem{http.StatusConflict, "no_account",
		"No hay ninguna cuenta con esta cédula. Si debe tenerla, su jefe la pide con la matriz de creación de usuarios."}
	errHelpDeskNotManaged = &helpDeskProblem{http.StatusForbidden, "forbidden",
		"No administras esta cuenta: pásale el caso a quien la administra."}
	errHelpDeskInactive = &helpDeskProblem{http.StatusConflict, "account_inactive",
		"La cuenta está desactivada. Si la persona sigue trabajando, su jefe debe pedir que la reactiven."}
)

// attendCase corre fn dentro de una transacción con el caso bloqueado: el
// caso debe existir y estar abierto y, si account, tener una cuenta activa
// que quien atiende administra. Al terminar, el caso queda EN_PROCESO a
// nombre de quien atiende y la respuesta trae el caso actualizado y extra.
func (a *app) attendCase(w http.ResponseWriter, r *http.Request, account bool,
	fn func(tx pgx.Tx, v helpDeskCaseView, u helpDeskAccountRow) (map[string]any, error)) {
	c := auth.From(r.Context())
	ctx := r.Context()
	id, ok := httpx.PathID(w, r, "id")
	if !ok {
		return
	}
	var out map[string]any
	err := db.InTx(ctx, a.pool, func(tx pgx.Tx) error {
		v, u, err := a.loadHelpDeskCase(ctx, tx, id, true)
		if errors.Is(err, pgx.ErrNoRows) {
			return errHelpDeskNotFound
		}
		if err != nil {
			return err
		}
		if v.Estado != helpDeskEstadoAbierto && v.Estado != helpDeskEstadoEnProceso {
			return errHelpDeskClosed
		}
		if account {
			switch {
			case u.ID == nil:
				return errHelpDeskNoAccount
			case !canAttend(c, u):
				return errHelpDeskNotManaged
			case u.IsActive == nil || !*u.IsActive:
				return errHelpDeskInactive
			}
		}
		if out, err = fn(tx, v, u); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `
			UPDATE mesa_ayuda_casos SET estado = $2, atendido_por_user_id = $3::bigint
			 WHERE id = $1::bigint`, id, helpDeskEstadoEnProceso, c.UserID)
		return err
	})
	if a.helpDeskFailed(w, r, err) {
		return
	}
	a.respondHelpDeskCase(w, r, id, out)
}

// helpDeskFailed responde el error, si lo hay, y dice si hubo.
func (a *app) helpDeskFailed(w http.ResponseWriter, r *http.Request, err error) bool {
	if err == nil {
		return false
	}
	var p *helpDeskProblem
	if errors.As(err, &p) {
		httpx.Error(w, p.status, p.code, p.message)
		return true
	}
	httpx.Internal(w, r, err)
	return true
}

// respondHelpDeskCase responde el caso, tal como lo ve quien atiende, junto
// con extra.
func (a *app) respondHelpDeskCase(w http.ResponseWriter, r *http.Request, id int64, extra map[string]any) {
	ctx := r.Context()
	v, u, err := a.scanHelpDeskCase(a.pool.QueryRow(ctx, helpDeskCaseSelect+`WHERE c.id = $2::bigint`, mfaDefaultRequired, id))
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	out := map[string]any{"caso": presentHelpDeskCase(auth.From(ctx), v, u, a.helpDeskLabels())}
	for k, val := range extra {
		out[k] = val
	}
	httpx.JSON(w, http.StatusOK, out)
}

// handleHelpDeskTake pone el caso a nombre de quien lo atiende. Si ya lo
// tiene otra persona responde 409 con su nombre; si ya era suyo, no cambia.
func (a *app) handleHelpDeskTake(w http.ResponseWriter, r *http.Request) {
	c := auth.From(r.Context())
	a.attendCase(w, r, false, func(_ pgx.Tx, v helpDeskCaseView, _ helpDeskAccountRow) (map[string]any, error) {
		if v.Estado == helpDeskEstadoEnProceso && v.AtendidoPorID != nil && *v.AtendidoPorID != c.UserID {
			name := "otra persona"
			if v.AtendidoPor != nil {
				name = *v.AtendidoPor
			}
			return nil, &helpDeskProblem{http.StatusConflict, "case_taken",
				fmt.Sprintf("Este caso ya lo está atendiendo %s.", name)}
		}
		return nil, nil
	})
}

// handleHelpDeskResetPassword restablece la contraseña de la cuenta del
// caso: contraseña temporal, sin bloqueo y con sus sesiones cerradas. La
// contraseña temporal se muestra una sola vez.
func (a *app) handleHelpDeskResetPassword(w http.ResponseWriter, r *http.Request) {
	c := auth.From(r.Context())
	password, hash, err := newTempPassword()
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	a.attendCase(w, r, true, func(tx pgx.Tx, v helpDeskCaseView, u helpDeskAccountRow) (map[string]any, error) {
		if err := setTempPassword(r.Context(), tx, *u.ID, hash); err != nil {
			return nil, err
		}
		slog.Info("mesa de ayuda: contraseña restablecida", "caso", v.ID, "por", c.UserID, "usuario", *u.ID)
		return map[string]any{"username": v.Cedula, "temporary_password": password}, nil
	})
	// Las sesiones cerradas dejan de valer de inmediato.
	a.sessions.Forget()
}

// handleHelpDeskResetMFA reinicia la verificación en dos pasos de la cuenta
// del caso. Queda en el historial de la verificación con el número del caso.
func (a *app) handleHelpDeskResetMFA(w http.ResponseWriter, r *http.Request) {
	c := auth.From(r.Context())
	a.attendCase(w, r, true, func(tx pgx.Tx, v helpDeskCaseView, u helpDeskAccountRow) (map[string]any, error) {
		err := resetMFA(r.Context(), tx, mfaResetRequest{
			Actor: c.UserID, Target: *u.ID, Role: *u.Role,
			Enrolled: u.MFAEnrolled != nil && *u.MFAEnrolled,
			Origen:   fmt.Sprintf("caso %d de la mesa de ayuda", v.ID), IP: httpx.ClientIP(r),
		})
		if err != nil {
			return nil, err
		}
		slog.Info("mesa de ayuda: verificación en dos pasos reiniciada", "caso", v.ID, "por", c.UserID, "usuario", *u.ID)
		return nil, nil
	})
	a.sessions.Forget()
}

// handleHelpDeskClose cierra el caso: {"resultado": "RESUELTO" | "DESCARTADO",
// "nota": "..."}. La nota dice qué se hizo o por qué se descarta.
func (a *app) handleHelpDeskClose(w http.ResponseWriter, r *http.Request) {
	c := auth.From(r.Context())
	ctx := r.Context()
	id, ok := httpx.PathID(w, r, "id")
	if !ok {
		return
	}
	var in struct {
		Resultado string `json:"resultado"`
		Nota      string `json:"nota"`
	}
	if !httpx.Decode(w, r, &in) {
		return
	}
	errs := map[string]string{}
	if in.Resultado != helpDeskEstadoResuelto && in.Resultado != helpDeskEstadoDescartado {
		errs["resultado"] = "Elige si el caso quedó resuelto o se descarta."
	}
	nota := cleanHelpDeskText(in.Nota)
	if n := utf8.RuneCountInString(nota); n < helpDeskNoteMin || n > helpDeskNoteMax {
		errs["nota"] = fmt.Sprintf("Escribe qué se hizo (%d a %d caracteres).", helpDeskNoteMin, helpDeskNoteMax)
	} else if tempPasswordRe.MatchString(nota) {
		// La nota le llega a la persona en el aviso de cierre: una contraseña
		// nunca viaja por correo.
		errs["nota"] = "Quita la contraseña de la nota: la nota le llega a la persona por correo."
	}
	if len(errs) > 0 {
		httpx.FieldErrors(w, errs)
		return
	}
	// Al cerrar queda en la cola el aviso de cierre, si el caso tiene correo.
	// Si el de recibido no se envió por el tope de la dirección, este tampoco.
	var closed int
	var aviso *string
	err := a.pool.QueryRow(ctx, `
		WITH caso AS (
			UPDATE mesa_ayuda_casos
			   SET estado = $2, atendido_por_user_id = $3::bigint, atendido_at = now(), nota_atencion = $4
			 WHERE id = $1::bigint AND estado = ANY($5::text[])
			RETURNING id, correo IS NOT NULL AS con_correo),
		aviso AS (
			INSERT INTO mesa_ayuda_correos (caso_id, tipo, estado, error)
			SELECT caso.id, 'CERRADO',
			       CASE WHEN r.estado = 'OMITIDO' THEN 'OMITIDO' ELSE 'PENDIENTE' END,
			       CASE WHEN r.estado = 'OMITIDO' THEN 'Tampoco se envió el aviso de recibido.' END
			  FROM caso
			  LEFT JOIN mesa_ayuda_correos r ON r.caso_id = caso.id AND r.tipo = 'RECIBIDO'
			 WHERE caso.con_correo
			ON CONFLICT (caso_id, tipo) DO NOTHING
			RETURNING estado)
		SELECT (SELECT count(*) FROM caso), (SELECT estado FROM aviso)`,
		id, in.Resultado, c.UserID, nota, helpDeskOpen).Scan(&closed, &aviso)
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	if aviso != nil && *aviso == mailPendiente {
		a.mailer.notify()
	}
	if closed == 0 {
		var exists bool
		if err := a.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM mesa_ayuda_casos WHERE id = $1::bigint)`, id).
			Scan(&exists); err != nil {
			httpx.Internal(w, r, err)
			return
		}
		if exists {
			a.helpDeskFailed(w, r, errHelpDeskClosed)
		} else {
			a.helpDeskFailed(w, r, errHelpDeskNotFound)
		}
		return
	}
	slog.Info("mesa de ayuda: caso cerrado", "caso", id, "por", c.UserID, "resultado", in.Resultado)
	a.respondHelpDeskCase(w, r, id, nil)
}
