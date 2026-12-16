package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/davidfa98/Tipificador_Tigo/services/shared/auth"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/db"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/httpx"
)

// Administración de la verificación en dos pasos, en el módulo Usuarios:
//
//   - Un interruptor por rol para exigirla o no. La del Administrador no se
//     puede apagar.
//   - Una lista de exclusión: a quien esté en ella no se le pide aunque su rol
//     la exija. El Administrador no puede quedar en ella.
//   - Reiniciar la verificación de un usuario (celular perdido): borra su
//     secreto y sus códigos de respaldo, y en el siguiente ingreso se enrola
//     de nuevo.
//   - El historial: quién hizo qué y cuándo, incluidos los enrolamientos y el
//     uso de códigos de respaldo.
//
// Solo el Administrador y el Líder ven y cambian esto. No depende de la matriz
// de permisos: cualquier otro rol recibe 403 aunque llame a la API directamente.
var mfaAdminRoles = []string{auth.RoleAdministrador, auth.RoleLider}

// Acciones del historial de la verificación en dos pasos (mfa_audit).
const (
	mfaRolActivado        = "ROL_ACTIVADO"
	mfaRolDesactivado     = "ROL_DESACTIVADO"
	mfaExclusionAgregada  = "EXCLUSION_AGREGADA"
	mfaExclusionQuitada   = "EXCLUSION_QUITADA"
	mfaReinicio           = "REINICIO"
	mfaEnrolamiento       = "ENROLAMIENTO"
	mfaCodigoRespaldo     = "CODIGO_RESPALDO"
	msgAdminAlwaysMFA     = "La verificación en dos pasos del Administrador es obligatoria y no se puede apagar."
	msgAdminNotExcludable = "El Administrador no puede quedar en la lista de exclusión: su verificación es obligatoria."
)

// mfaEvent es un registro del historial.
type mfaEvent struct {
	Actor   int64
	Target  *int64
	Role    *string
	Accion  string
	Detalle string
	IP      string
}

// mfaAudit guarda un registro del historial dentro de la transacción tx.
func mfaAudit(ctx context.Context, tx pgx.Tx, e mfaEvent) error {
	var detalle, ip *string
	if e.Detalle != "" {
		detalle = &e.Detalle
	}
	if e.IP != "" {
		ip = &e.IP
	}
	_, err := tx.Exec(ctx, `
		INSERT INTO mfa_audit (actor_user_id, target_user_id, role, accion, detalle, ip)
		VALUES ($1::bigint, $2::bigint, $3, $4, $5, $6)`, e.Actor, e.Target, e.Role, e.Accion, detalle, ip)
	return err
}

// routesMFA registra las rutas de administración de la verificación.
func (a *app) routesMFA(mux *http.ServeMux) {
	g, roles := a.guard, mfaAdminRoles
	mux.Handle("GET /api/mfa/settings", g.RequireRole(roles, a.handleMFASettings))
	mux.Handle("PUT /api/mfa/roles", g.RequireRole(roles, a.handleMFARoles))
	mux.Handle("GET /api/mfa/users", g.RequireRole(roles, a.handleMFAUsers))
	mux.Handle("POST /api/mfa/exclusions", g.RequireRole(roles, a.handleMFAExclude))
	mux.Handle("DELETE /api/mfa/exclusions/{id}", g.RequireRole(roles, a.handleMFAInclude))
	mux.Handle("POST /api/mfa/users/{id}/reset", g.RequireRole(roles, a.handleMFAReset))
	mux.Handle("GET /api/mfa/audit", g.RequireRole(roles, a.handleMFAAudit))
}

type mfaRoleSetting struct {
	Role     string `json:"role"`
	Required bool   `json:"required"`
	// Locked: no se puede cambiar (la del Administrador).
	Locked bool   `json:"locked"`
	Reason string `json:"reason,omitempty"`
}

// readMFARoles lee el interruptor de cada rol, en el orden de auth.AllRoles.
func readMFARoles(ctx context.Context, q querier) ([]mfaRoleSetting, error) {
	current := map[string]bool{}
	for _, role := range mfaDefaultRequired {
		current[role] = true
	}
	rows, err := q.Query(ctx, `SELECT role, required FROM mfa_role_settings`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var role string
		var required bool
		if err := rows.Scan(&role, &required); err != nil {
			return nil, err
		}
		current[role] = required
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]mfaRoleSetting, 0, len(auth.AllRoles))
	for _, role := range auth.AllRoles {
		s := mfaRoleSetting{Role: role, Required: current[role]}
		if role == auth.RoleAdministrador {
			s.Required, s.Locked, s.Reason = true, true, msgAdminAlwaysMFA
		}
		out = append(out, s)
	}
	return out, nil
}

func (a *app) handleMFASettings(w http.ResponseWriter, r *http.Request) {
	roles, err := readMFARoles(r.Context(), a.pool)
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"roles": roles})
}

// handleMFARoles cambia los interruptores por rol: {"roles": {"SUPERVISOR_CALL": true}}.
// Cada cambio queda en el historial.
func (a *app) handleMFARoles(w http.ResponseWriter, r *http.Request) {
	c := auth.From(r.Context())
	var in struct {
		Roles map[string]bool `json:"roles"`
	}
	if !httpx.Decode(w, r, &in) {
		return
	}
	if len(in.Roles) == 0 {
		httpx.Error(w, http.StatusBadRequest, "invalid_roles", "Envía al menos un rol para cambiar.")
		return
	}
	for role, required := range in.Roles {
		if !auth.ValidRole(role) {
			httpx.Error(w, http.StatusBadRequest, "invalid_roles", fmt.Sprintf("El rol %q no existe.", role))
			return
		}
		if role == auth.RoleAdministrador && !required {
			httpx.Error(w, http.StatusUnprocessableEntity, "locked_mfa", msgAdminAlwaysMFA)
			return
		}
	}
	ctx := r.Context()
	ip := httpx.ClientIP(r)
	var updated []mfaRoleSetting
	changes := 0
	err := db.InTx(ctx, a.pool, func(tx pgx.Tx) error {
		// Dos personas guardando a la vez pasan de una en una, para que el
		// historial registre el valor anterior correcto.
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('tipificador:mfa', 0))`); err != nil {
			return err
		}
		current, err := readMFARoles(ctx, tx)
		if err != nil {
			return err
		}
		changes = 0
		for _, s := range current {
			want, ok := in.Roles[s.Role]
			if !ok || s.Locked || want == s.Required {
				continue
			}
			if _, err := tx.Exec(ctx, `
				INSERT INTO mfa_role_settings (role, required, updated_by_user_id, updated_at)
				VALUES ($1, $2::boolean, $3::bigint, now())
				ON CONFLICT (role) DO UPDATE
				   SET required = EXCLUDED.required, updated_by_user_id = EXCLUDED.updated_by_user_id,
				       updated_at = EXCLUDED.updated_at`, s.Role, want, c.UserID); err != nil {
				return err
			}
			accion := mfaRolDesactivado
			if want {
				accion = mfaRolActivado
			}
			role := s.Role
			if err := mfaAudit(ctx, tx, mfaEvent{Actor: c.UserID, Role: &role, Accion: accion, IP: ip}); err != nil {
				return err
			}
			changes++
			slog.Info("verificación en dos pasos por rol cambiada", "por", c.UserID, "rol", s.Role, "exigida", want)
		}
		updated, err = readMFARoles(ctx, tx)
		return err
	})
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"roles": updated, "changes": changes})
}

// mfaUserView es el estado de la verificación de un usuario.
type mfaUserView struct {
	ID         int64      `json:"id"`
	Username   string     `json:"username"`
	FullName   string     `json:"full_name"`
	Role       string     `json:"role"`
	IsActive   bool       `json:"is_active"`
	EnrolledAt *time.Time `json:"enrolled_at"`
	// Excluded: está en la lista de exclusión.
	Excluded   bool       `json:"excluded"`
	ExcludedAt *time.Time `json:"excluded_at"`
	ExcludedBy *string    `json:"excluded_by"`
	// Required: se le pide la verificación al ingresar (por su rol y la lista).
	Required bool `json:"required"`
	// BackupCodesLeft: códigos de respaldo sin usar.
	BackupCodesLeft int `json:"backup_codes_left"`
}

// mfaUserSelect lee el estado de la verificación de los usuarios. param es el
// parámetro con los roles que la exigen por defecto (mfaDefaultRequired).
func mfaUserSelect(param string) string {
	return `
SELECT u.id, u.username, u.full_name, u.role, u.is_active, u.mfa_enrolled_at,
       x.user_id IS NOT NULL, x.created_at, xb.full_name,
       ` + mfaRequiredExpr(param) + `,
       (SELECT count(*) FROM mfa_backup_codes b WHERE b.user_id = u.id AND b.used_at IS NULL)
  FROM users u
  LEFT JOIN mfa_role_settings s ON s.role = u.role
  LEFT JOIN mfa_exclusions x ON x.user_id = u.id
  LEFT JOIN users xb ON xb.id = x.added_by_user_id `
}

func scanMFAUser(row pgx.Row) (mfaUserView, error) {
	var v mfaUserView
	err := row.Scan(&v.ID, &v.Username, &v.FullName, &v.Role, &v.IsActive, &v.EnrolledAt,
		&v.Excluded, &v.ExcludedAt, &v.ExcludedBy, &v.Required, &v.BackupCodesLeft)
	return v, err
}

func (a *app) loadMFAUser(ctx context.Context, id int64) (mfaUserView, error) {
	return scanMFAUser(a.pool.QueryRow(ctx, mfaUserSelect("$2")+"WHERE u.id = $1::bigint", id, mfaDefaultRequired))
}

// handleMFAUsers busca usuarios de cualquier rol por nombre o cédula, con el
// estado de su verificación. Con excluidos=true lista solo la lista de
// exclusión. Parámetros: q, excluidos, page y page_size.
func (a *app) handleMFAUsers(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	page := queryInt(r, "page", 1)
	pageSize := min(queryInt(r, "page_size", usersPageSizeDefault), usersPageSizeMax)
	onlyExcluded := query.Get("excluidos") == "true"
	terms := searchTerms(query.Get("q"))
	// $1: solo la lista de exclusión; $2: palabras buscadas en el nombre o la cédula.
	const where = `
		 WHERE ($1::boolean IS FALSE OR x.user_id IS NOT NULL)
		   AND NOT EXISTS (
		         SELECT 1 FROM unnest($2::text[]) AS term
		          WHERE NOT (u.username LIKE term ESCAPE '\' OR ` + foldNameSQL + ` LIKE term ESCAPE '\'))`
	ctx := r.Context()
	var total int64
	if err := a.pool.QueryRow(ctx, `SELECT count(*) FROM users u LEFT JOIN mfa_exclusions x ON x.user_id = u.id`+where,
		onlyExcluded, terms).Scan(&total); err != nil {
		httpx.Internal(w, r, err)
		return
	}
	users := []mfaUserView{}
	offset := int64(page-1) * int64(pageSize)
	if offset < total {
		// La lista de exclusión primero (la más reciente arriba) y después los
		// activos por nombre.
		rows, err := a.pool.Query(ctx, mfaUserSelect("$3")+where+`
			 ORDER BY x.created_at DESC NULLS LAST, u.is_active DESC, u.full_name ASC, u.id ASC
			 LIMIT $4::int OFFSET $5::bigint`, onlyExcluded, terms, mfaDefaultRequired, pageSize, offset)
		if err != nil {
			httpx.Internal(w, r, err)
			return
		}
		defer rows.Close()
		for rows.Next() {
			v, err := scanMFAUser(rows)
			if err != nil {
				httpx.Internal(w, r, err)
				return
			}
			users = append(users, v)
		}
		if err := rows.Err(); err != nil {
			httpx.Internal(w, r, err)
			return
		}
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"users": users, "total": total, "page": page, "page_size": pageSize})
}

// mfaTarget carga el usuario de la ruta. Si no existe responde 404.
func (a *app) mfaTarget(w http.ResponseWriter, r *http.Request, id int64) (mfaUserView, bool) {
	v, err := a.loadMFAUser(r.Context(), id)
	if errors.Is(err, pgx.ErrNoRows) {
		httpx.Error(w, http.StatusNotFound, "not_found", "El usuario no existe.")
		return v, false
	}
	if err != nil {
		httpx.Internal(w, r, err)
		return v, false
	}
	return v, true
}

// handleMFAExclude agrega un usuario a la lista de exclusión: {"user_id": 12}.
func (a *app) handleMFAExclude(w http.ResponseWriter, r *http.Request) {
	c := auth.From(r.Context())
	var in struct {
		UserID int64 `json:"user_id"`
	}
	if !httpx.Decode(w, r, &in) {
		return
	}
	target, ok := a.mfaTarget(w, r, in.UserID)
	if !ok {
		return
	}
	if target.Role == auth.RoleAdministrador {
		httpx.Error(w, http.StatusUnprocessableEntity, "mfa_admin_not_excludable", msgAdminNotExcludable)
		return
	}
	ctx := r.Context()
	err := db.InTx(ctx, a.pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `
			INSERT INTO mfa_exclusions (user_id, added_by_user_id) VALUES ($1::bigint, $2::bigint)
			ON CONFLICT (user_id) DO NOTHING`, target.ID, c.UserID)
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		role := target.Role
		return mfaAudit(ctx, tx, mfaEvent{Actor: c.UserID, Target: &target.ID, Role: &role,
			Accion: mfaExclusionAgregada, IP: httpx.ClientIP(r)})
	})
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	slog.Info("usuario agregado a la lista de exclusión de la verificación", "por", c.UserID, "usuario", target.ID)
	a.respondMFAUser(w, r, target.ID)
}

// handleMFAInclude quita un usuario de la lista de exclusión.
func (a *app) handleMFAInclude(w http.ResponseWriter, r *http.Request) {
	c := auth.From(r.Context())
	id, ok := httpx.PathID(w, r, "id")
	if !ok {
		return
	}
	target, ok := a.mfaTarget(w, r, id)
	if !ok {
		return
	}
	ctx := r.Context()
	err := db.InTx(ctx, a.pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `DELETE FROM mfa_exclusions WHERE user_id = $1::bigint`, target.ID)
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		role := target.Role
		return mfaAudit(ctx, tx, mfaEvent{Actor: c.UserID, Target: &target.ID, Role: &role,
			Accion: mfaExclusionQuitada, IP: httpx.ClientIP(r)})
	})
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	slog.Info("usuario quitado de la lista de exclusión de la verificación", "por", c.UserID, "usuario", target.ID)
	a.respondMFAUser(w, r, target.ID)
}

// handleMFAReset reinicia la verificación de un usuario (por ejemplo, porque
// perdió el celular): borra su secreto y sus códigos de respaldo, quita el
// bloqueo por intentos y cierra sus sesiones. En su siguiente ingreso se
// enrola de nuevo. Un Líder no puede reiniciar la de un Administrador.
func (a *app) handleMFAReset(w http.ResponseWriter, r *http.Request) {
	c := auth.From(r.Context())
	id, ok := httpx.PathID(w, r, "id")
	if !ok {
		return
	}
	target, ok := a.mfaTarget(w, r, id)
	if !ok {
		return
	}
	if target.Role == auth.RoleAdministrador && c.Role != auth.RoleAdministrador {
		httpx.Error(w, http.StatusForbidden, "forbidden",
			"Solo un Administrador puede reiniciar la verificación de un Administrador.")
		return
	}
	ctx := r.Context()
	err := db.InTx(ctx, a.pool, func(tx pgx.Tx) error {
		return resetMFA(ctx, tx, mfaResetRequest{
			Actor: c.UserID, KeepSession: c.SessionID, Target: target.ID, Role: target.Role,
			Enrolled: target.EnrolledAt != nil, IP: httpx.ClientIP(r),
		})
	})
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	a.sessions.Forget()
	slog.Info("verificación en dos pasos reiniciada", "por", c.UserID, "usuario", target.ID)
	a.respondMFAUser(w, r, target.ID)
}

// mfaResetRequest describe un reinicio de la verificación de un usuario.
type mfaResetRequest struct {
	Actor int64
	// KeepSession es la sesión que no se cierra: la de quien reinicia su
	// propia verificación. Vacío cierra todas.
	KeepSession string
	Target      int64
	Role        string
	// Enrolled: el usuario tenía la verificación configurada.
	Enrolled bool
	// Origen se agrega al historial, por ejemplo el caso de la mesa de ayuda.
	Origen string
	IP     string
}

// resetMFA reinicia la verificación de un usuario dentro de tx: borra su
// secreto y sus códigos de respaldo, quita el bloqueo por intentos, cierra sus
// sesiones abiertas y lo deja en el historial. Quien llama debe olvidar las
// sesiones recordadas (a.sessions.Forget) cuando la transacción termine.
func resetMFA(ctx context.Context, tx pgx.Tx, req mfaResetRequest) error {
	if _, err := tx.Exec(ctx, `
		UPDATE users SET mfa_secret = NULL, mfa_enrolled_at = NULL, mfa_last_step = NULL,
		                 mfa_failed_attempts = 0, locked_until = NULL
		 WHERE id = $1::bigint`, req.Target); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM mfa_backup_codes WHERE user_id = $1::bigint`, req.Target); err != nil {
		return err
	}
	// Se cierran sus sesiones abiertas; si se reinicia la propia, se conserva
	// la actual.
	if _, err := tx.Exec(ctx, `
		UPDATE user_sessions SET revoked_at = now()
		 WHERE user_id = $1::bigint AND revoked_at IS NULL AND id::text <> $2`,
		req.Target, req.KeepSession); err != nil {
		return err
	}
	detalle := "No tenía la verificación configurada"
	if req.Enrolled {
		detalle = "Secreto y códigos de respaldo borrados"
	}
	if req.Origen != "" {
		detalle += " (" + req.Origen + ")"
	}
	role := req.Role
	return mfaAudit(ctx, tx, mfaEvent{Actor: req.Actor, Target: &req.Target, Role: &role,
		Accion: mfaReinicio, Detalle: detalle, IP: req.IP})
}

func (a *app) respondMFAUser(w http.ResponseWriter, r *http.Request, id int64) {
	v, err := a.loadMFAUser(r.Context(), id)
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"user": v})
}

type mfaAuditEntry struct {
	ID             int64     `json:"id"`
	Accion         string    `json:"accion"`
	Role           *string   `json:"role"`
	Detalle        *string   `json:"detalle"`
	IP             *string   `json:"ip"`
	CreatedAt      time.Time `json:"created_at"`
	ActorID        int64     `json:"actor_id"`
	Actor          string    `json:"actor"`
	ActorUsername  string    `json:"actor_username"`
	TargetID       *int64    `json:"target_id"`
	Target         *string   `json:"target"`
	TargetUsername *string   `json:"target_username"`
}

// handleMFAAudit entrega el historial de la verificación, del más reciente al
// más antiguo, paginado.
func (a *app) handleMFAAudit(w http.ResponseWriter, r *http.Request) {
	page := queryInt(r, "page", 1)
	pageSize := min(queryInt(r, "page_size", 20), 100)
	ctx := r.Context()
	var total int64
	if err := a.pool.QueryRow(ctx, `SELECT count(*) FROM mfa_audit`).Scan(&total); err != nil {
		httpx.Internal(w, r, err)
		return
	}
	items := []mfaAuditEntry{}
	rows, err := a.pool.Query(ctx, `
		SELECT m.id, m.accion, m.role, m.detalle, m.ip, m.created_at,
		       m.actor_user_id, ua.full_name, ua.username, m.target_user_id, ut.full_name, ut.username
		  FROM mfa_audit m
		  JOIN users ua ON ua.id = m.actor_user_id
		  LEFT JOIN users ut ON ut.id = m.target_user_id
		 ORDER BY m.created_at DESC, m.id DESC
		 LIMIT $1::int OFFSET $2::bigint`, pageSize, int64(page-1)*int64(pageSize))
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	defer rows.Close()
	for rows.Next() {
		var e mfaAuditEntry
		if err := rows.Scan(&e.ID, &e.Accion, &e.Role, &e.Detalle, &e.IP, &e.CreatedAt,
			&e.ActorID, &e.Actor, &e.ActorUsername, &e.TargetID, &e.Target, &e.TargetUsername); err != nil {
			httpx.Internal(w, r, err)
			return
		}
		items = append(items, e)
	}
	if err := rows.Err(); err != nil {
		httpx.Internal(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"items": items, "total": total, "page": page, "page_size": pageSize})
}
