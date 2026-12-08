package main

import (
	"context"
	"crypto/rand"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"golang.org/x/crypto/bcrypt"

	"github.com/davidfa98/Tipificador_Tigo/services/shared/auth"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/db"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/governance"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/httpx"
)

type userView struct {
	ID                 int64      `json:"id"`
	Username           string     `json:"username"`
	FullName           string     `json:"full_name"`
	Role               string     `json:"role"`
	TiendaID           *int64     `json:"tienda_id"`
	Tienda             *string    `json:"tienda"`
	IsActive           bool       `json:"is_active"`
	MustChangePassword bool       `json:"must_change_password"`
	Locked             bool       `json:"locked"`
	LastLoginAt        *time.Time `json:"last_login_at"`
	CreatedAt          time.Time  `json:"created_at"`
}

const userViewSelect = `
SELECT u.id, u.username, u.full_name, u.role, u.tienda_id, t.label, u.is_active, u.must_change_password,
       (u.locked_until IS NOT NULL AND u.locked_until > now()), u.last_login_at, u.created_at
  FROM users u LEFT JOIN catalog_items t ON t.id = u.tienda_id `

func scanUserView(row pgx.Row) (userView, error) {
	var v userView
	err := row.Scan(&v.ID, &v.Username, &v.FullName, &v.Role, &v.TiendaID, &v.Tienda, &v.IsActive,
		&v.MustChangePassword, &v.Locked, &v.LastLoginAt, &v.CreatedAt)
	return v, err
}

// scopeTienda devuelve la tienda a la que queda limitado el actor, si aplica:
// un Supervisor Tienda solo administra asesores de su propia tienda.
func scopeTienda(c *auth.Claims) *int64 {
	if c.Role == auth.RoleSupervisorTienda {
		return c.TiendaID
	}
	return nil
}

// tempPassword genera una contraseña temporal legible que cumple la política.
func tempPassword() (string, error) {
	const letters = "abcdefghjkmnpqrstuvwxyzABCDEFGHJKMNPQRSTUVWXYZ"
	const digits = "23456789"
	buf := make([]byte, 12)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	out := make([]byte, 12)
	for i, b := range buf {
		if i%4 == 3 {
			out[i] = digits[int(b)%len(digits)]
		} else {
			out[i] = letters[int(b)%len(letters)]
		}
	}
	return string(out), nil
}

const cedulaTaken = "Ya existe un usuario con esa cédula."

func (a *app) handleListUsers(w http.ResponseWriter, r *http.Request) {
	c := auth.From(r.Context())
	roles := auth.CreatableRoles(c.Role)
	if want := r.URL.Query().Get("role"); want != "" {
		if !slices.Contains(roles, want) {
			httpx.JSON(w, http.StatusOK, map[string]any{"users": []userView{}})
			return
		}
		roles = []string{want}
	}
	rows, err := a.pool.Query(r.Context(), userViewSelect+`
		 WHERE u.role = ANY($1::text[]) AND u.id <> $2::bigint
		   AND ($3::bigint IS NULL OR u.tienda_id = $3::bigint)
		 ORDER BY u.is_active DESC, u.full_name ASC
		 LIMIT 1000`, roles, c.UserID, scopeTienda(c))
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	defer rows.Close()
	users := []userView{}
	for rows.Next() {
		v, err := scanUserView(rows)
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
	httpx.JSON(w, http.StatusOK, map[string]any{"users": users})
}

// resolveTienda aplica las reglas de tienda para el rol destino y devuelve la
// tienda final o un mensaje de error.
func (a *app) resolveTienda(ctx context.Context, c *auth.Claims, role string, requested *int64) (*int64, string, error) {
	if !auth.RoleNeedsTienda(role) {
		return nil, "", nil
	}
	if scope := scopeTienda(c); scope != nil {
		if requested != nil && *requested != *scope {
			return nil, "Solo puedes asignar tu propia tienda.", nil
		}
		requested = scope
	}
	if requested == nil {
		return nil, "Selecciona la tienda del usuario.", nil
	}
	var ok bool
	err := a.pool.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM catalog_items
		                WHERE id = $1::bigint AND catalog_type = 'TIENDA' AND is_active)`, *requested).Scan(&ok)
	if err != nil {
		return nil, "", err
	}
	if !ok {
		return nil, "La tienda no está en el catálogo activo.", nil
	}
	return requested, "", nil
}

func (a *app) handleCreateUser(w http.ResponseWriter, r *http.Request) {
	c := auth.From(r.Context())
	var in struct {
		Username string `json:"username"`
		FullName string `json:"full_name"`
		Role     string `json:"role"`
		TiendaID *int64 `json:"tienda_id"`
	}
	if !httpx.Decode(w, r, &in) {
		return
	}
	// Bloqueo de escalamiento de privilegios: el rol destino debe estar en la
	// lista que el rol del actor puede crear.
	if !auth.CanManageRole(c.Role, in.Role) {
		httpx.Error(w, http.StatusForbidden, "forbidden_role", "Tu rol no puede crear usuarios con ese rol.")
		return
	}
	errs := map[string]string{}
	// El usuario de ingreso es la cédula del empleado.
	username := governance.NormalizeUsername(in.Username)
	if !governance.ValidCedula(username) {
		errs["username"] = governance.CedulaRuleMessage
	}
	fullName := governance.NormalizeLabel(in.FullName)
	if n := len([]rune(fullName)); n < 3 || n > 80 {
		errs["full_name"] = "Escribe el nombre completo (3 a 80 caracteres)."
	}
	tienda, msg, err := a.resolveTienda(r.Context(), c, in.Role, in.TiendaID)
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	if msg != "" {
		errs["tienda_id"] = msg
	}
	if len(errs) > 0 {
		httpx.FieldErrors(w, errs)
		return
	}
	password, err := tempPassword()
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcryptCost)
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	var id int64
	err = a.pool.QueryRow(r.Context(), `
		INSERT INTO users (username, password_hash, full_name, role, tienda_id, must_change_password, created_by_user_id)
		VALUES ($1, $2, $3, $4, $5::bigint, TRUE, $6::bigint) RETURNING id`,
		username, string(hash), fullName, in.Role, tienda, c.UserID).Scan(&id)
	if _, dup := db.IsUniqueViolation(err); dup {
		httpx.FieldErrors(w, map[string]string{"username": cedulaTaken})
		return
	}
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	v, err := scanUserView(a.pool.QueryRow(r.Context(), userViewSelect+"WHERE u.id = $1::bigint", id))
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	// La contraseña temporal se muestra una sola vez; no queda guardada en claro.
	httpx.JSON(w, http.StatusCreated, map[string]any{"user": v, "temporary_password": password})
}

// loadManaged carga el usuario destino y verifica que esté dentro del alcance del actor.
func (a *app) loadManaged(w http.ResponseWriter, r *http.Request) (userView, bool) {
	c := auth.From(r.Context())
	id, ok := httpx.PathID(w, r, "id")
	if !ok {
		return userView{}, false
	}
	v, err := scanUserView(a.pool.QueryRow(r.Context(), userViewSelect+"WHERE u.id = $1::bigint", id))
	if errors.Is(err, pgx.ErrNoRows) {
		httpx.Error(w, http.StatusNotFound, "not_found", "El usuario no existe.")
		return userView{}, false
	}
	if err != nil {
		httpx.Internal(w, r, err)
		return userView{}, false
	}
	scope := scopeTienda(c)
	outOfScope := scope != nil && (v.TiendaID == nil || *v.TiendaID != *scope)
	if v.ID == c.UserID || !auth.CanManageRole(c.Role, v.Role) || outOfScope {
		httpx.Error(w, http.StatusForbidden, "forbidden", "No puedes administrar este usuario.")
		return userView{}, false
	}
	return v, true
}

func (a *app) handleUpdateUser(w http.ResponseWriter, r *http.Request) {
	c := auth.From(r.Context())
	target, ok := a.loadManaged(w, r)
	if !ok {
		return
	}
	var in struct {
		Username *string `json:"username"`
		FullName *string `json:"full_name"`
		IsActive *bool   `json:"is_active"`
		TiendaID *int64  `json:"tienda_id"`
	}
	if !httpx.Decode(w, r, &in) {
		return
	}
	errs := map[string]string{}
	// Corregir la cédula (usuario de ingreso). Sirve también para pasar a
	// cédula a un usuario creado antes con letras.
	username := target.Username
	if in.Username != nil {
		username = governance.NormalizeUsername(*in.Username)
		if username != target.Username && !governance.ValidCedula(username) {
			errs["username"] = governance.CedulaRuleMessage
		}
	}
	fullName := target.FullName
	if in.FullName != nil {
		fullName = governance.NormalizeLabel(*in.FullName)
		if n := len([]rune(fullName)); n < 3 || n > 80 {
			errs["full_name"] = "Escribe el nombre completo (3 a 80 caracteres)."
		}
	}
	tienda := target.TiendaID
	if in.TiendaID != nil {
		t, msg, err := a.resolveTienda(r.Context(), c, target.Role, in.TiendaID)
		if err != nil {
			httpx.Internal(w, r, err)
			return
		}
		if msg != "" {
			errs["tienda_id"] = msg
		}
		tienda = t
	}
	if len(errs) > 0 {
		httpx.FieldErrors(w, errs)
		return
	}
	isActive := target.IsActive
	if in.IsActive != nil {
		isActive = *in.IsActive
	}
	// Al desactivar se revocan las sesiones abiertas del usuario.
	_, err := a.pool.Exec(r.Context(), `
		WITH upd AS (
			UPDATE users SET full_name = $2, is_active = $3, tienda_id = $4::bigint, username = $5
			 WHERE id = $1::bigint)
		UPDATE user_sessions SET revoked_at = now()
		 WHERE user_id = $1::bigint AND revoked_at IS NULL AND NOT $3::boolean`,
		target.ID, fullName, isActive, tienda, username)
	if _, dup := db.IsUniqueViolation(err); dup {
		httpx.FieldErrors(w, map[string]string{"username": cedulaTaken})
		return
	}
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	v, err := scanUserView(a.pool.QueryRow(r.Context(), userViewSelect+"WHERE u.id = $1::bigint", target.ID))
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"user": v})
}

func (a *app) handleResetPassword(w http.ResponseWriter, r *http.Request) {
	target, ok := a.loadManaged(w, r)
	if !ok {
		return
	}
	password, err := tempPassword()
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcryptCost)
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	_, err = a.pool.Exec(r.Context(), `
		WITH upd AS (
			UPDATE users SET password_hash = $2, must_change_password = TRUE, failed_attempts = 0, locked_until = NULL
			 WHERE id = $1::bigint)
		UPDATE user_sessions SET revoked_at = now() WHERE user_id = $1::bigint AND revoked_at IS NULL`,
		target.ID, string(hash))
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{
		"username": target.Username, "temporary_password": password,
	})
}
