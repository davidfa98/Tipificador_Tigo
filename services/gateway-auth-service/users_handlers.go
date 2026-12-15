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
	"github.com/davidfa98/Tipificador_Tigo/services/shared/scope"
)

type userView struct {
	ID       int64   `json:"id"`
	Username string  `json:"username"`
	FullName string  `json:"full_name"`
	Role     string  `json:"role"`
	TiendaID *int64  `json:"tienda_id"`
	Tienda   *string `json:"tienda"`
	// Regional: la de la tienda asignada.
	RegionalID *int64  `json:"regional_id"`
	Regional   *string `json:"regional"`
	// Entidad: la operación a la que queda limitado un usuario de Call Center.
	// Sin entidad (null) es Mixto, que está desactivado: queda por asignar.
	EntidadID          *int64     `json:"entidad_id"`
	Entidad            *string    `json:"entidad"`
	IsActive           bool       `json:"is_active"`
	MustChangePassword bool       `json:"must_change_password"`
	Locked             bool       `json:"locked"`
	LastLoginAt        *time.Time `json:"last_login_at"`
	CreatedAt          time.Time  `json:"created_at"`
}

const userViewSelect = `
SELECT u.id, u.username, u.full_name, u.role, u.tienda_id, t.label, t.parent_id, r.label,
       u.entidad_id, e.label, u.is_active, u.must_change_password,
       (u.locked_until IS NOT NULL AND u.locked_until > now()), u.last_login_at, u.created_at
  FROM users u
  LEFT JOIN catalog_items t ON t.id = u.tienda_id
  LEFT JOIN catalog_items r ON r.id = t.parent_id
  LEFT JOIN catalog_items e ON e.id = u.entidad_id `

func scanUserView(row pgx.Row) (userView, error) {
	var v userView
	err := row.Scan(&v.ID, &v.Username, &v.FullName, &v.Role, &v.TiendaID, &v.Tienda, &v.RegionalID, &v.Regional,
		&v.EntidadID, &v.Entidad, &v.IsActive, &v.MustChangePassword, &v.Locked, &v.LastLoginAt, &v.CreatedAt)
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

// entidadMixto es el valor del filtro del listado para los usuarios de Call
// Center sin entidad: los que siguen en Mixto y hay que reasignar.
const entidadMixto = "mixto"

// Mensajes de alcance. Se responden con 403: el intento sale de lo que el
// supervisor puede administrar, aunque la petición esté bien formada.
const (
	msgOtherEntity   = "Solo puedes crear y administrar usuarios de tu misma entidad."
	msgOtherRegional = "Solo puedes crear y administrar usuarios de tu misma regional."
	msgOtherStore    = "Solo puedes crear y administrar usuarios de tu misma tienda."
)

// assignment es el resultado de resolver un dato de alcance (la entidad o la
// tienda) de un usuario que se crea o se edita. Como mucho trae uno de los dos
// mensajes: forbidden cuando el valor pedido está fuera del alcance de quien
// lo pide (403) y field cuando el valor no es válido (422).
type assignment struct {
	id        *int64
	field     string
	forbidden string
}

// forbiddenScope responde 403 a un intento de crear o editar fuera del
// alcance permitido.
func forbiddenScope(w http.ResponseWriter, msg string) {
	httpx.Error(w, http.StatusForbidden, "forbidden_scope", msg)
}

// resolveEntidad aplica las reglas de entidad para un usuario con rol role:
//
//   - La entidad solo aplica a los roles de Call Center.
//   - Un Supervisor Call solo administra usuarios de su misma entidad: se
//     asigna sola y pedir otra es un intento fuera de su alcance.
//   - Para quien elige (Líder y Administrador) debe ser una operación del
//     catálogo activo. Sin entidad es Mixto, que solo se acepta si está
//     activado.
func (a *app) resolveEntidad(ctx context.Context, uf scope.UserFilter, role string, requested *int64) (assignment, error) {
	if !auth.RoleUsesEntidad(role) {
		if requested != nil {
			return assignment{field: "La entidad solo aplica a los roles de Call Center."}, nil
		}
		return assignment{}, nil
	}
	if uf.EntidadID != nil {
		if requested != nil && *requested != *uf.EntidadID {
			return assignment{forbidden: msgOtherEntity}, nil
		}
		return assignment{id: uf.EntidadID}, nil
	}
	if requested == nil {
		if a.mixto {
			return assignment{}, nil
		}
		return assignment{field: "Selecciona la entidad del usuario."}, nil
	}
	var ok bool
	err := a.pool.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM catalog_items
		                WHERE id = $1::bigint AND catalog_type = 'OPERACION' AND is_active)`, *requested).Scan(&ok)
	if err != nil {
		return assignment{}, err
	}
	if !ok {
		return assignment{field: "La entidad no está en el catálogo activo de operaciones."}, nil
	}
	return assignment{id: requested}, nil
}

// resolveTienda aplica las reglas de tienda y regional para un usuario con rol
// role. tienda y regional son lo que pide la petición:
//
//   - La tienda solo aplica a los roles de tienda, y su regional es la de la
//     tienda en el catálogo.
//   - Un Supervisor Tienda solo administra usuarios de su misma regional: la
//     regional se asigna sola y pedir otra, o una tienda de otra, es un intento
//     fuera de su alcance.
//   - Si no se pide tienda y la regional tiene una sola tienda activa, se
//     asigna esa.
func (a *app) resolveTienda(ctx context.Context, uf scope.UserFilter, role string, tienda, regional *int64) (assignment, error) {
	if !auth.RoleNeedsTienda(role) {
		return assignment{}, nil
	}
	if uf.TiendaID != nil {
		// Supervisor cuya tienda no tiene regional: solo su propia tienda.
		if tienda != nil && *tienda != *uf.TiendaID {
			return assignment{forbidden: msgOtherStore}, nil
		}
		return assignment{id: uf.TiendaID}, nil
	}
	if uf.RegionalID != nil {
		if regional != nil && *regional != *uf.RegionalID {
			return assignment{forbidden: msgOtherRegional}, nil
		}
		regional = uf.RegionalID
	}
	if tienda == nil {
		if regional == nil {
			return assignment{field: "Selecciona la tienda del usuario."}, nil
		}
		var ids []int64
		if err := a.pool.QueryRow(ctx, `
			SELECT COALESCE(array_agg(id), '{}') FROM (
				SELECT id FROM catalog_items
				 WHERE catalog_type = 'TIENDA' AND is_active AND parent_id = $1::bigint
				 ORDER BY id LIMIT 2) t`, *regional).Scan(&ids); err != nil {
			return assignment{}, err
		}
		if len(ids) != 1 {
			return assignment{field: "Selecciona la tienda del usuario."}, nil
		}
		return assignment{id: &ids[0]}, nil
	}
	var parent *int64
	err := a.pool.QueryRow(ctx, `
		SELECT parent_id FROM catalog_items
		 WHERE id = $1::bigint AND catalog_type = 'TIENDA' AND is_active`, *tienda).Scan(&parent)
	if errors.Is(err, pgx.ErrNoRows) {
		return assignment{field: "La tienda no está en el catálogo activo."}, nil
	}
	if err != nil {
		return assignment{}, err
	}
	if regional != nil && (parent == nil || *parent != *regional) {
		if uf.RegionalID != nil {
			return assignment{forbidden: msgOtherRegional}, nil
		}
		return assignment{field: "La tienda no pertenece a la regional seleccionada."}, nil
	}
	return assignment{id: tienda}, nil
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

// handleListUsers entrega una página de los usuarios que el actor administra:
// los de los roles que puede crear y, si es supervisor, solo los de su entidad
// o de su regional. Parámetros opcionales: q (nombre o cédula), role, estado
// (activos o inactivos), entidad (el id de la operación, o "mixto" para los de
// Call Center que siguen sin entidad), page y page_size.
func (a *app) handleListUsers(w http.ResponseWriter, r *http.Request) {
	c := auth.From(r.Context())
	query := r.URL.Query()
	page := queryInt(r, "page", 1)
	pageSize := min(queryInt(r, "page_size", usersPageSizeDefault), usersPageSizeMax)
	sc, err := scope.Load(r.Context(), a.pool, c, a.mixto)
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	uf := sc.Users()
	respond := func(users []userView, total int64) {
		out := map[string]any{"users": users, "total": total, "page": page, "page_size": pageSize}
		// Un supervisor sin entidad o sin tienda no administra a nadie: se le
		// explica por qué la lista sale vacía.
		if msg := sc.UsersUnassigned(); msg != "" {
			out["aviso"] = msg
		}
		httpx.JSON(w, http.StatusOK, out)
	}
	if uf.None {
		respond([]userView{}, 0)
		return
	}

	roles := uf.Roles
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
	// Entidad: "mixto" (de Call Center y sin entidad) o el id de la operación.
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

	// Las tres últimas condiciones son el alcance de quien consulta: se aplican
	// siempre en la base, no dependen de lo que pida la petición.
	const where = `
		 WHERE u.role = ANY($1::text[]) AND u.id <> $2::bigint
		   AND ($3::boolean IS NULL OR u.is_active = $3::boolean)
		   AND NOT EXISTS (
		         SELECT 1 FROM unnest($4::text[]) AS term
		          WHERE NOT (u.username LIKE term ESCAPE '\' OR ` + foldNameSQL + ` LIKE term ESCAPE '\'))
		   AND ($5::bigint IS NULL OR (u.entidad_id = $5::bigint AND u.role = ANY($7::text[])))
		   AND (NOT $6::boolean OR (u.entidad_id IS NULL AND u.role = ANY($7::text[])))
		   AND ($8::bigint IS NULL OR u.entidad_id = $8::bigint)
		   AND ($9::bigint IS NULL OR u.tienda_id = $9::bigint)
		   AND ($10::bigint IS NULL OR EXISTS (
		         SELECT 1 FROM catalog_items st WHERE st.id = u.tienda_id AND st.parent_id = $10::bigint))`
	args := []any{roles, c.UserID, active, searchTerms(query.Get("q")), entidad, soloMixto, auth.RolesWithEntidad,
		uf.EntidadID, uf.TiendaID, uf.RegionalID}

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
		 LIMIT $11::int OFFSET $12::bigint`, append(args, pageSize, offset)...)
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

// handleCreateUser crea un usuario dentro del alcance de quien lo crea. El
// alcance se valida aquí, en el servidor, aunque la petición venga manipulada:
// crear un rol, una entidad o una regional fuera de lo permitido responde 403.
//
//   - Líder (y Administrador): elige la entidad de un usuario de Call
//     Center y la tienda, y con ella la regional, de uno de tienda.
//   - Supervisor Call: solo Asesores Call Center, y de su misma entidad, que se
//     asigna sola.
//   - Supervisor Tienda: solo Asesores Tienda, y de su misma regional, que se
//     asigna sola; elige la tienda dentro de ella.
func (a *app) handleCreateUser(w http.ResponseWriter, r *http.Request) {
	c := auth.From(r.Context())
	var in struct {
		Username string `json:"username"`
		FullName string `json:"full_name"`
		Role     string `json:"role"`
		TiendaID *int64 `json:"tienda_id"`
		// Regional elegida en el formulario. No se guarda (la regional es la
		// de la tienda): sirve para comprobar que la tienda le pertenece.
		RegionalID *int64 `json:"regional_id"`
		// Entidad del usuario: el id de una operación.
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
	sc, err := scope.Load(r.Context(), a.pool, c, a.mixto)
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	uf := sc.Users()
	if uf.None {
		forbiddenScope(w, sc.UsersUnassigned())
		return
	}
	entidad, err := a.resolveEntidad(r.Context(), uf, in.Role, in.EntidadID)
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	tienda, err := a.resolveTienda(r.Context(), uf, in.Role, in.TiendaID, in.RegionalID)
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	// Fuera del alcance manda sobre cualquier otro error del formulario.
	for _, as := range []assignment{entidad, tienda} {
		if as.forbidden != "" {
			slog.Warn("intento de crear un usuario fuera del alcance", "por", c.UserID, "rol", c.Role, "motivo", as.forbidden)
			forbiddenScope(w, as.forbidden)
			return
		}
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
	if tienda.field != "" {
		errs["tienda_id"] = tienda.field
	}
	if entidad.field != "" {
		errs["entidad_id"] = entidad.field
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
		username, string(hash), fullName, in.Role, tienda.id, entidad.id, c.UserID).Scan(&id)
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

// loadManaged carga el usuario destino y verifica que esté dentro del alcance
// del actor: un rol que puede administrar y, si el actor es supervisor, de su
// misma entidad o de su misma regional. Fuera del alcance responde 403, sea
// para verlo, editarlo, activarlo, desactivarlo o restablecer su contraseña.
func (a *app) loadManaged(w http.ResponseWriter, r *http.Request) (userView, scope.UserFilter, bool) {
	c := auth.From(r.Context())
	id, ok := httpx.PathID(w, r, "id")
	if !ok {
		return userView{}, scope.UserFilter{}, false
	}
	sc, err := scope.Load(r.Context(), a.pool, c, a.mixto)
	if err != nil {
		httpx.Internal(w, r, err)
		return userView{}, scope.UserFilter{}, false
	}
	uf := sc.Users()
	v, err := scanUserView(a.pool.QueryRow(r.Context(), userViewSelect+"WHERE u.id = $1::bigint", id))
	if errors.Is(err, pgx.ErrNoRows) {
		httpx.Error(w, http.StatusNotFound, "not_found", "El usuario no existe.")
		return userView{}, uf, false
	}
	if err != nil {
		httpx.Internal(w, r, err)
		return userView{}, uf, false
	}
	if v.ID == c.UserID || !uf.Covers(v.Role, v.EntidadID, v.RegionalID, v.TiendaID) {
		httpx.Error(w, http.StatusForbidden, "forbidden", "No puedes administrar este usuario.")
		return userView{}, uf, false
	}
	return v, uf, true
}

func (a *app) handleUpdateUser(w http.ResponseWriter, r *http.Request) {
	c := auth.From(r.Context())
	target, uf, ok := a.loadManaged(w, r)
	if !ok {
		return
	}
	var in struct {
		Username *string `json:"username"`
		FullName *string `json:"full_name"`
		IsActive *bool   `json:"is_active"`
		TiendaID *int64  `json:"tienda_id"`
		// Regional elegida junto con la tienda; ver handleCreateUser.
		RegionalID *int64 `json:"regional_id"`
		// Entidad: el id de una operación, o ausente para no cambiarla. null
		// es Mixto, que solo se acepta si está activado.
		EntidadID optionalID `json:"entidad_id"`
	}
	if !httpx.Decode(w, r, &in) {
		return
	}
	// Alcance: el usuario destino ya está dentro (loadManaged); aquí se impide
	// sacarlo de él. Un supervisor no puede pasar a nadie a otra entidad ni a
	// otra regional, aunque manipule la petición.
	tienda, entidad := assignment{id: target.TiendaID}, assignment{id: target.EntidadID}
	if in.TiendaID != nil || in.RegionalID != nil {
		t, err := a.resolveTienda(r.Context(), uf, target.Role, in.TiendaID, in.RegionalID)
		if err != nil {
			httpx.Internal(w, r, err)
			return
		}
		tienda = t
	}
	if in.EntidadID.Set {
		e, err := a.resolveEntidad(r.Context(), uf, target.Role, in.EntidadID.Value)
		if err != nil {
			httpx.Internal(w, r, err)
			return
		}
		// Quitarle la entidad a alguien es sacarlo de la del supervisor.
		if in.EntidadID.Value == nil && uf.EntidadID != nil && auth.RoleUsesEntidad(target.Role) {
			e = assignment{forbidden: msgOtherEntity}
		}
		entidad = e
	}
	for _, as := range []assignment{entidad, tienda} {
		if as.forbidden != "" {
			slog.Warn("intento de editar un usuario fuera del alcance", "por", c.UserID, "rol", c.Role,
				"usuario", target.ID, "motivo", as.forbidden)
			forbiddenScope(w, as.forbidden)
			return
		}
	}
	errs := map[string]string{}
	if tienda.field != "" {
		errs["tienda_id"] = tienda.field
	}
	if entidad.field != "" {
		errs["entidad_id"] = entidad.field
	}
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
	if len(errs) > 0 {
		httpx.FieldErrors(w, errs)
		return
	}
	isActive := target.IsActive
	if in.IsActive != nil {
		isActive = *in.IsActive
	}
	// Al desactivar se revocan las sesiones abiertas del usuario. El cambio de
	// entidad o de tienda aplica de inmediato: cada servicio lee el alcance de
	// la base en cada petición.
	_, err := a.pool.Exec(r.Context(), `
		WITH upd AS (
			UPDATE users SET full_name = $2, is_active = $3, tienda_id = $4::bigint, username = $5,
			                 entidad_id = $6::bigint
			 WHERE id = $1::bigint)
		UPDATE user_sessions SET revoked_at = now()
		 WHERE user_id = $1::bigint AND revoked_at IS NULL AND NOT $3::boolean`,
		target.ID, fullName, isActive, tienda.id, username, entidad.id)
	if _, dup := db.IsUniqueViolation(err); dup {
		httpx.FieldErrors(w, map[string]string{"username": cedulaTaken})
		return
	}
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	if !isActive {
		a.sessions.Forget()
	}
	v, err := scanUserView(a.pool.QueryRow(r.Context(), userViewSelect+"WHERE u.id = $1::bigint", target.ID))
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	if !sameID(target.EntidadID, v.EntidadID) {
		slog.Info("entidad de usuario cambiada", "por", c.UserID, "usuario", target.ID,
			"antes", a.entidadLabel(target.Entidad), "ahora", a.entidadLabel(v.Entidad))
	}
	if !sameID(target.TiendaID, v.TiendaID) {
		slog.Info("tienda de usuario cambiada", "por", c.UserID, "usuario", target.ID,
			"antes", labelOr(target.Tienda, "ninguna"), "ahora", labelOr(v.Tienda, "ninguna"),
			"regional", labelOr(v.Regional, "ninguna"))
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"user": v})
}

func sameID(a, b *int64) bool {
	return (a == nil && b == nil) || (a != nil && b != nil && *a == *b)
}

func (a *app) entidadLabel(label *string) string {
	return labelOr(label, scope.NoEntityLabel(a.mixto))
}

// labelOr devuelve la etiqueta o, si no hay, el texto por defecto.
func labelOr(label *string, def string) string {
	if label == nil {
		return def
	}
	return *label
}

func (a *app) handleResetPassword(w http.ResponseWriter, r *http.Request) {
	target, _, ok := a.loadManaged(w, r)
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
	a.sessions.Forget()
	httpx.JSON(w, http.StatusOK, map[string]any{
		"username": target.Username, "temporary_password": password,
	})
}
