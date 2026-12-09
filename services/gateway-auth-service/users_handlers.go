package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"golang.org/x/crypto/bcrypt"

	"github.com/davidfa98/Tipificador_Tigo/services/shared/auth"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/db"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/governance"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/httpx"
)

type userView struct {
	ID       int64   `json:"id"`
	Username string  `json:"username"`
	FullName string  `json:"full_name"`
	Role     string  `json:"role"`
	TiendaID *int64  `json:"tienda_id"`
	Tienda   *string `json:"tienda"`
	// Entidad: la operación cuyas solicitudes atiende en Gestión. Sin entidad
	// (null) es Mixto: atiende todas.
	EntidadID          *int64     `json:"entidad_id"`
	Entidad            *string    `json:"entidad"`
	IsActive           bool       `json:"is_active"`
	MustChangePassword bool       `json:"must_change_password"`
	Locked             bool       `json:"locked"`
	LastLoginAt        *time.Time `json:"last_login_at"`
	CreatedAt          time.Time  `json:"created_at"`
}

const userViewSelect = `
SELECT u.id, u.username, u.full_name, u.role, u.tienda_id, t.label, u.entidad_id, e.label,
       u.is_active, u.must_change_password,
       (u.locked_until IS NOT NULL AND u.locked_until > now()), u.last_login_at, u.created_at
  FROM users u
  LEFT JOIN catalog_items t ON t.id = u.tienda_id
  LEFT JOIN catalog_items e ON e.id = u.entidad_id `

func scanUserView(row pgx.Row) (userView, error) {
	var v userView
	err := row.Scan(&v.ID, &v.Username, &v.FullName, &v.Role, &v.TiendaID, &v.Tienda, &v.EntidadID, &v.Entidad,
		&v.IsActive, &v.MustChangePassword, &v.Locked, &v.LastLoginAt, &v.CreatedAt)
	return v, err
}

// optionalID distingue, en un cuerpo JSON, un campo que no vino (no se cambia)
// de uno que vino en null (se deja vacío). Hace falta para la entidad, donde
// null significa Mixto.
type optionalID struct {
	Set   bool
	Value *int64
}

func (o *optionalID) UnmarshalJSON(b []byte) error {
	o.Set = true
	if string(b) == "null" {
		o.Value = nil
		return nil
	}
	var v int64
	if err := json.Unmarshal(b, &v); err != nil {
		return err
	}
	o.Value = &v
	return nil
}

// entidadMixto es el valor del filtro del listado para los usuarios sin
// entidad, que atienden todas las operaciones.
const entidadMixto = "mixto"

// resolveEntidad valida la entidad pedida: debe ser una operación del catálogo
// activo. nil es Mixto y siempre es válido.
func (a *app) resolveEntidad(ctx context.Context, requested *int64) (string, error) {
	if requested == nil {
		return "", nil
	}
	var ok bool
	err := a.pool.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM catalog_items
		                WHERE id = $1::bigint AND catalog_type = 'OPERACION' AND is_active)`, *requested).Scan(&ok)
	if err != nil {
		return "", err
	}
	if !ok {
		return "La entidad no está en el catálogo activo de operaciones.", nil
	}
	return "", nil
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

// Listado de usuarios: se busca y se pagina en la base de datos, así la
// pantalla responde igual con veinte usuarios que con varios miles.
const (
	usersPageSizeDefault = 20
	usersPageSizeMax     = 100
	usersSearchMaxLen    = 80
	usersSearchMaxTerms  = 5
)

// foldNameSQL deja el nombre en minúsculas y sin tildes para comparar. Debe dar
// el mismo resultado que foldSearch, que hace lo mismo con el texto buscado.
const foldNameSQL = `translate(lower(u.full_name),
	'áàäâéèëêíìïîóòöôúùüûñÁÀÄÂÉÈËÊÍÌÏÎÓÒÖÔÚÙÜÛÑ', 'aaaaeeeeiiiioooouuuunaaaaeeeeiiiioooouuuun')`

var searchFolder = strings.NewReplacer(
	"á", "a", "à", "a", "ä", "a", "â", "a", "é", "e", "è", "e", "ë", "e", "ê", "e",
	"í", "i", "ì", "i", "ï", "i", "î", "i", "ó", "o", "ò", "o", "ö", "o", "ô", "o",
	"ú", "u", "ù", "u", "ü", "u", "û", "u", "ñ", "n")

// foldSearch pasa el texto a minúsculas y le quita las tildes.
func foldSearch(s string) string {
	return searchFolder.Replace(strings.ToLower(s))
}

var likeEscaper = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

// searchTerms convierte el texto buscado en patrones LIKE. Un usuario coincide
// si cada palabra aparece en su nombre o en su cédula, sin importar el orden,
// las mayúsculas ni las tildes. Una cédula escrita con puntos o espacios se
// busca solo con sus dígitos.
func searchTerms(q string) []string {
	// Los caracteres de control no forman parte de un nombre y la base no
	// acepta algunos (como el nulo) dentro de un texto.
	q = strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, q))
	if utf8.RuneCountInString(q) > usersSearchMaxLen {
		q = string([]rune(q)[:usersSearchMaxLen])
	}
	if q == "" {
		return nil
	}
	words := strings.Fields(foldSearch(q))
	if n := governance.NormalizeUsername(q); strings.Trim(n, "0123456789") == "" {
		words = []string{n}
	}
	if len(words) > usersSearchMaxTerms {
		words = words[:usersSearchMaxTerms]
	}
	for i, w := range words {
		words[i] = "%" + likeEscaper.Replace(w) + "%"
	}
	return words
}

// queryInt lee un entero positivo de la consulta; si falta o es inválido usa def.
func queryInt(r *http.Request, name string, def int) int {
	n, err := strconv.Atoi(r.URL.Query().Get(name))
	if err != nil || n < 1 {
		return def
	}
	return n
}

// handleListUsers entrega una página de los usuarios que el actor administra.
// Parámetros opcionales: q (nombre o cédula), role, estado (activos o
// inactivos), entidad (el id de la operación o "mixto"), page y page_size.
func (a *app) handleListUsers(w http.ResponseWriter, r *http.Request) {
	c := auth.From(r.Context())
	query := r.URL.Query()
	page := queryInt(r, "page", 1)
	pageSize := min(queryInt(r, "page_size", usersPageSizeDefault), usersPageSizeMax)
	respond := func(users []userView, total int64) {
		httpx.JSON(w, http.StatusOK, map[string]any{
			"users": users, "total": total, "page": page, "page_size": pageSize,
		})
	}

	roles := auth.CreatableRoles(c.Role)
	if want := query.Get("role"); want != "" {
		if !slices.Contains(roles, want) {
			respond([]userView{}, 0)
			return
		}
		roles = []string{want}
	}
	var active *bool
	switch query.Get("estado") {
	case "activos":
		active = new(bool)
		*active = true
	case "inactivos":
		active = new(bool)
	}
	// Entidad: "mixto" (sin entidad) o el id de la operación.
	var entidad *int64
	soloMixto := false
	if want := query.Get("entidad"); want == entidadMixto {
		soloMixto = true
	} else if want != "" {
		id, err := strconv.ParseInt(want, 10, 64)
		if err != nil || id <= 0 {
			respond([]userView{}, 0)
			return
		}
		entidad = &id
	}

	const where = `
		 WHERE u.role = ANY($1::text[]) AND u.id <> $2::bigint
		   AND ($3::bigint IS NULL OR u.tienda_id = $3::bigint)
		   AND ($4::boolean IS NULL OR u.is_active = $4::boolean)
		   AND NOT EXISTS (
		         SELECT 1 FROM unnest($5::text[]) AS term
		          WHERE NOT (u.username LIKE term ESCAPE '\' OR ` + foldNameSQL + ` LIKE term ESCAPE '\'))
		   AND ($6::bigint IS NULL OR u.entidad_id = $6::bigint)
		   AND (NOT $7::boolean OR u.entidad_id IS NULL)`
	args := []any{roles, c.UserID, scopeTienda(c), active, searchTerms(query.Get("q")), entidad, soloMixto}

	var total int64
	if err := a.pool.QueryRow(r.Context(), `SELECT count(*) FROM users u`+where, args...).Scan(&total); err != nil {
		httpx.Internal(w, r, err)
		return
	}
	users := []userView{}
	offset := int64(page-1) * int64(pageSize)
	if offset >= total {
		respond(users, total)
		return
	}
	rows, err := a.pool.Query(r.Context(), userViewSelect+where+`
		 ORDER BY u.is_active DESC, u.full_name ASC, u.id ASC
		 LIMIT $8::int OFFSET $9::bigint`, append(args, pageSize, offset)...)
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	defer rows.Close()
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
	respond(users, total)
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
		// Entidad del usuario: el id de una operación, o null para Mixto.
		EntidadID *int64 `json:"entidad_id"`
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
	msg, err = a.resolveEntidad(r.Context(), in.EntidadID)
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	if msg != "" {
		errs["entidad_id"] = msg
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
		INSERT INTO users (username, password_hash, full_name, role, tienda_id, entidad_id,
		                   must_change_password, created_by_user_id)
		VALUES ($1, $2, $3, $4, $5::bigint, $6::bigint, TRUE, $7::bigint) RETURNING id`,
		username, string(hash), fullName, in.Role, tienda, in.EntidadID, c.UserID).Scan(&id)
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
		// Entidad: el id de una operación, null para pasar al usuario a Mixto,
		// o ausente para no cambiarla.
		EntidadID optionalID `json:"entidad_id"`
	}
	if !httpx.Decode(w, r, &in) {
		return
	}
	errs := map[string]string{}
	// Corregir la cédula, que es el usuario de ingreso.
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
	// La entidad se puede cambiar en cualquier momento, por ejemplo para pasar
	// a un asesor a Mixto y apoyar una cola represada. Aplica de inmediato: la
	// cola la consulta en cada petición.
	entidad := target.EntidadID
	if in.EntidadID.Set {
		msg, err := a.resolveEntidad(r.Context(), in.EntidadID.Value)
		if err != nil {
			httpx.Internal(w, r, err)
			return
		}
		if msg != "" {
			errs["entidad_id"] = msg
		}
		entidad = in.EntidadID.Value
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
			UPDATE users SET full_name = $2, is_active = $3, tienda_id = $4::bigint, username = $5,
			                 entidad_id = $6::bigint
			 WHERE id = $1::bigint)
		UPDATE user_sessions SET revoked_at = now()
		 WHERE user_id = $1::bigint AND revoked_at IS NULL AND NOT $3::boolean`,
		target.ID, fullName, isActive, tienda, username, entidad)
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
	if !sameID(target.EntidadID, v.EntidadID) {
		slog.Info("entidad de usuario cambiada", "por", c.UserID, "usuario", target.ID,
			"antes", entidadLabel(target.Entidad), "ahora", entidadLabel(v.Entidad))
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"user": v})
}

func sameID(a, b *int64) bool {
	return (a == nil && b == nil) || (a != nil && b != nil && *a == *b)
}

func entidadLabel(label *string) string {
	if label == nil {
		return "Mixto"
	}
	return *label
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
