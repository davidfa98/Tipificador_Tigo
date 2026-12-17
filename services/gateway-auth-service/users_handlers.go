package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"golang.org/x/crypto/bcrypt"

	"github.com/davidfa98/Tipificador_Tigo/services/shared/auth"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/db"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/governance"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/httpx"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/pii"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/scope"
)

type userView struct {
	ID       int64  `json:"id"`
	Username string `json:"username"`
	FullName string `json:"full_name"`
	// Email es el correo registrado, descifrado. Ahí le llegan los avisos de
	// la mesa de ayuda. null en usuarios creados antes de pedirlo.
	Email    *string `json:"email"`
	Role     string  `json:"role"`
	TiendaID *int64  `json:"tienda_id"`
	Tienda   *string `json:"tienda"`
	// Regional: la de la tienda asignada.
	RegionalID *int64  `json:"regional_id"`
	Regional   *string `json:"regional"`
	// Entidad: la operación a la que queda limitado un usuario de Call Center.
	// Sin entidad (null) es Mixto, que está desactivado: queda por asignar.
	EntidadID *int64  `json:"entidad_id"`
	Entidad   *string `json:"entidad"`
	// Entidad de Call Center (ABAI, Emtelco, Tigo) de un Asesor Call o
	// Supervisor Call. No es la operación: esa va en EntidadID.
	EntidadCallID      *int64     `json:"entidad_call_id"`
	EntidadCall        *string    `json:"entidad_call"`
	IsActive           bool       `json:"is_active"`
	MustChangePassword bool       `json:"must_change_password"`
	Locked             bool       `json:"locked"`
	LastLoginAt        *time.Time `json:"last_login_at"`
	CreatedAt          time.Time  `json:"created_at"`
}

const userViewSelect = `
SELECT u.id, u.username, u.full_name, u.email, u.role, u.tienda_id, t.label, t.parent_id, r.label,
       u.entidad_id, e.label, u.is_active, u.must_change_password,
       (u.locked_until IS NOT NULL AND u.locked_until > now()), u.last_login_at, u.created_at,
       u.entidad_call_id, ec.label
  FROM users u
  LEFT JOIN catalog_items t ON t.id = u.tienda_id
  LEFT JOIN catalog_items r ON r.id = t.parent_id
  LEFT JOIN catalog_items e ON e.id = u.entidad_id
  LEFT JOIN catalog_items ec ON ec.id = u.entidad_call_id `

// scanUserView lee una fila de userViewSelect y descifra el correo.
func (a *app) scanUserView(row pgx.Row) (userView, error) {
	var v userView
	err := row.Scan(&v.ID, &v.Username, &v.FullName, &v.Email, &v.Role, &v.TiendaID, &v.Tienda, &v.RegionalID, &v.Regional,
		&v.EntidadID, &v.Entidad, &v.IsActive, &v.MustChangePassword, &v.Locked, &v.LastLoginAt, &v.CreatedAt,
		&v.EntidadCallID, &v.EntidadCall)
	if err != nil {
		return v, err
	}
	v.Email, err = a.cipher.DecryptPtr(pii.Email, v.Email)
	return v, err
}

// Mensajes del correo de un usuario.
const (
	emailRuleMessage = "Escribe un correo válido, por ejemplo nombre@correo.com."
	emailTaken       = "Ya existe un usuario con ese correo."
	// usersEmailKey es el índice que no deja repetir un correo.
	usersEmailKey = "users_email_hash_key"
)

// userEmail normaliza y valida el correo de un usuario y lo devuelve cifrado,
// con su huella. Si no es válido devuelve ok en false.
func (a *app) userEmail(raw string) (encrypted, hash string, ok bool, err error) {
	email := governance.NormalizeEmail(raw)
	if !governance.ValidEmail(email) {
		return "", "", false, nil
	}
	encrypted, err = a.cipher.Encrypt(pii.Email, email)
	if err != nil {
		return "", "", false, err
	}
	return encrypted, a.cipher.Index(pii.Email, email), true, nil
}

// duplicateUserField dice qué campo repite otro usuario: la cédula o el correo.
func duplicateUserField(constraint string) map[string]string {
	if constraint == usersEmailKey {
		return map[string]string{"email": emailTaken}
	}
	return map[string]string{"username": cedulaTaken}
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

// assignment es el resultado de resolver un dato de alcance (la entidad o la
// tienda) de un usuario que se crea o se edita: el valor a guardar o, si lo
// pedido no es válido, el mensaje para ese campo (422).
type assignment struct {
	id    *int64
	field string
}

// resolveEntidad aplica las reglas de entidad para un usuario con rol role:
//
//   - La entidad solo aplica a los roles de Call Center.
//   - Debe ser una operación del catálogo activo. Sin entidad es Mixto, que
//     solo se acepta si está activado.
func (a *app) resolveEntidad(ctx context.Context, role string, requested *int64) (assignment, error) {
	if !auth.RoleUsesEntidad(role) {
		if requested != nil {
			return assignment{field: "La operación solo aplica a los roles de Call Center."}, nil
		}
		return assignment{}, nil
	}
	if requested == nil {
		if a.mixto {
			return assignment{}, nil
		}
		return assignment{field: "Selecciona la operación del usuario."}, nil
	}
	var ok bool
	err := a.pool.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM catalog_items
		                WHERE id = $1::bigint AND catalog_type = 'OPERACION' AND is_active)`, *requested).Scan(&ok)
	if err != nil {
		return assignment{}, err
	}
	if !ok {
		return assignment{field: "La operación no está en el catálogo activo."}, nil
	}
	return assignment{id: requested}, nil
}

// resolveEntidadCall valida la entidad de Call Center (ABAI, Emtelco, Tigo) de
// un usuario. Es obligatoria para los roles de Call Center y no aplica a los
// demás. El Asesor Call pertenece siempre a un aliado: la entidad general
// (Tigo) es para quien supervisa a todas.
func (a *app) resolveEntidadCall(ctx context.Context, role string, requested *int64) (assignment, error) {
	if !auth.RoleUsesEntidad(role) {
		if requested != nil {
			return assignment{field: "La entidad solo aplica a los roles de Call Center."}, nil
		}
		return assignment{}, nil
	}
	if requested == nil {
		return assignment{field: "Selecciona la entidad del usuario."}, nil
	}
	var general bool
	err := a.pool.QueryRow(ctx, `
		SELECT alcance_general FROM catalog_items
		 WHERE id = $1::bigint AND catalog_type = 'ENTIDAD' AND is_active`, *requested).Scan(&general)
	if errors.Is(err, pgx.ErrNoRows) {
		return assignment{field: "La entidad no está en el catálogo activo."}, nil
	}
	if err != nil {
		return assignment{}, err
	}
	if general && role == auth.RoleAsesorCall {
		return assignment{field: "Un Asesor Call pertenece a un aliado de Call Center, no a la entidad general."}, nil
	}
	return assignment{id: requested}, nil
}

// managerScope es hasta dónde administra usuarios quien hace la petición.
//
// El Administrador, el Líder y el Back de Accesos administran a todos (all).
// El Supervisor Call solo ve y crea a los Asesores Call de su entidad de Call
// Center y de su operación: entidadCall y operacion son esos límites (nil es sin
// límite: la entidad general ve a todos los aliados, y Mixto todas las
// operaciones). none es que no alcanza a nadie: un supervisor sin entidad.
//
// Se lee de la base en cada petición, no del token: si a un supervisor lo
// cambian de entidad, el cambio rige de inmediato.
type managerScope struct {
	all, none   bool
	entidadCall *int64
	operacion   *int64
}

func (a *app) managerScopeOf(ctx context.Context, c *auth.Claims) (managerScope, error) {
	if auth.ManagesAllUsers(c.Role) {
		return managerScope{all: true}, nil
	}
	sc, err := scope.Load(ctx, a.pool, c, a.mixto)
	if err != nil {
		return managerScope{}, err
	}
	f := sc.Solicitudes()
	if f.None {
		return managerScope{none: true}, nil
	}
	return managerScope{entidadCall: f.EntidadCallID, operacion: f.OperacionID}, nil
}

// covers indica si un usuario con esa entidad de Call Center y esa operación
// está dentro del alcance.
func (m managerScope) covers(entidadCall, operacion *int64) bool {
	switch {
	case m.all:
		return true
	case m.none:
		return false
	}
	return (m.entidadCall == nil || (entidadCall != nil && *entidadCall == *m.entidadCall)) &&
		(m.operacion == nil || (operacion != nil && *operacion == *m.operacion))
}

const onlyAccessTeamEdits = "Solo el Administrador, el Líder y el Back de Accesos editan, desactivan o restablecen usuarios."

// Cambio de rol de un usuario que ya existe.
const (
	onlyAdminChangesRole = "Solo el Administrador cambia el rol de un usuario."
	// roleChangeRelease queda en el historial de cada gestión que el usuario
	// tenía abierta cuando le cambiaron el rol.
	roleChangeRelease = "Liberada por cambio de rol del asesor"
)

// resolveTienda aplica las reglas de tienda y regional para un usuario con rol
// role. tienda y regional son lo que pide la petición:
//
//   - La tienda solo aplica a los roles de tienda, y su regional es la de la
//     tienda en el catálogo.
//   - Si no se pide tienda y la regional tiene una sola tienda activa, se
//     asigna esa.
//   - Si se piden las dos, la tienda debe pertenecer a la regional.
func (a *app) resolveTienda(ctx context.Context, role string, tienda, regional *int64) (assignment, error) {
	if !auth.RoleNeedsTienda(role) {
		return assignment{}, nil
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
		return assignment{field: "La tienda no pertenece a la regional seleccionada."}, nil
	}
	return assignment{id: tienda}, nil
}

// tempPassword genera una contraseña temporal legible que cumple la política.
// Alfabeto de las contraseñas temporales: sin letras ni números que se
// confundan al dictarlas (l, i, o, 0, 1).
const (
	tempPasswordLetters = "abcdefghjkmnpqrstuvwxyzABCDEFGHJKMNPQRSTUVWXYZ"
	tempPasswordDigits  = "23456789"
)

// tempPasswordRe reconoce una contraseña temporal dentro de un texto: la mesa
// de ayuda no deja escribirla en la nota de cierre, que llega por correo.
var tempPasswordRe = regexp.MustCompile(`(?:[` + tempPasswordLetters + `]{3}[` + tempPasswordDigits + `]){3}`)

func tempPassword() (string, error) {
	const letters = tempPasswordLetters
	const digits = tempPasswordDigits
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
// los de los roles que su rol puede crear, de cualquier entidad y regional.
// Parámetros opcionales: q (nombre o cédula), role, estado (activos o
// inactivos), entidad (el id de la operación, o "mixto" para los de Call
// Center que siguen sin entidad), page y page_size.
func (a *app) handleListUsers(w http.ResponseWriter, r *http.Request) {
	c := auth.From(r.Context())
	query := r.URL.Query()
	page := queryInt(r, "page", 1)
	pageSize := min(queryInt(r, "page_size", usersPageSizeDefault), usersPageSizeMax)
	respond := func(users []userView, total int64) {
		httpx.JSON(w, http.StatusOK, map[string]any{"users": users, "total": total, "page": page, "page_size": pageSize})
	}

	// Los roles que administra quien consulta se aplican siempre en la base,
	// pida lo que pida la petición.
	ms, err := a.managerScopeOf(r.Context(), c)
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	if ms.none {
		respond([]userView{}, 0)
		return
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
	// Filtro por entidad de Call Center. Quien está limitado a una entidad y
	// pide otra no recibe nada: su propio límite va aparte, en la consulta.
	var entidadCall *int64
	if want := query.Get("entidad_call"); want != "" {
		id, err := strconv.ParseInt(want, 10, 64)
		if err != nil || id <= 0 {
			respond([]userView{}, 0)
			return
		}
		entidadCall = &id
	}

	const where = `
		 WHERE u.role = ANY($1::text[]) AND u.id <> $2::bigint
		   AND ($3::boolean IS NULL OR u.is_active = $3::boolean)
		   AND NOT EXISTS (
		         SELECT 1 FROM unnest($4::text[]) AS term
		          WHERE NOT (u.username LIKE term ESCAPE '\' OR ` + foldNameSQL + ` LIKE term ESCAPE '\'))
		   AND ($5::bigint IS NULL OR (u.entidad_id = $5::bigint AND u.role = ANY($7::text[])))
		   AND (NOT $6::boolean OR (u.entidad_id IS NULL AND u.role = ANY($7::text[])))
		   AND ($8::bigint IS NULL OR u.entidad_call_id = $8::bigint)
		   AND ($9::bigint IS NULL OR u.entidad_call_id = $9::bigint)
		   AND ($10::bigint IS NULL OR u.entidad_id = $10::bigint)`
	args := []any{roles, c.UserID, active, searchTerms(query.Get("q")), entidad, soloMixto, auth.RolesWithEntidad,
		entidadCall, ms.entidadCall, ms.operacion}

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
		v, err := a.scanUserView(rows)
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

// handleCreateUser crea un usuario. El control de accesos está centralizado:
// solo llegan aquí el Administrador, el Líder y el Back de Accesos, y el rol
// del usuario nuevo debe ser uno de los que su rol puede crear. Se valida
// aquí, en el servidor, aunque la petición venga manipulada: pedir otro rol
// responde 403.
//
// Quien crea elige la entidad de un usuario de Call Center y la tienda, y con
// ella la regional, de uno de tienda.
func (a *app) handleCreateUser(w http.ResponseWriter, r *http.Request) {
	c := auth.From(r.Context())
	var in struct {
		Username string `json:"username"`
		FullName string `json:"full_name"`
		// Email es obligatorio: ahí le llegan los avisos de la mesa de ayuda.
		Email    string `json:"email"`
		Role     string `json:"role"`
		TiendaID *int64 `json:"tienda_id"`
		// Regional elegida en el formulario. No se guarda (la regional es la
		// de la tienda): sirve para comprobar que la tienda le pertenece.
		RegionalID *int64 `json:"regional_id"`
		// Entidad del usuario: el id de una operación.
		EntidadID *int64 `json:"entidad_id"`
		// Entidad de Call Center: ABAI, Emtelco, Tigo.
		EntidadCallID *int64 `json:"entidad_call_id"`
	}
	if !httpx.Decode(w, r, &in) {
		return
	}
	// Bloqueo de escalamiento de privilegios: el rol destino debe estar en la
	// lista que el rol del actor puede crear.
	if !auth.CanManageRole(c.Role, in.Role) {
		slog.Warn("intento de crear un usuario con un rol no permitido", "por", c.UserID, "rol", c.Role, "pedido", in.Role)
		httpx.Error(w, http.StatusForbidden, "forbidden_role", "Tu rol no puede crear usuarios con ese rol.")
		return
	}
	ms, err := a.managerScopeOf(r.Context(), c)
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	if !ms.all {
		// Un supervisor crea asesores de su entidad y de su operación: si no
		// las indica se asumen las suyas, y si indica otras se rechaza.
		if in.EntidadCallID == nil {
			in.EntidadCallID = ms.entidadCall
		}
		if in.EntidadID == nil {
			in.EntidadID = ms.operacion
		}
		if !ms.covers(in.EntidadCallID, in.EntidadID) {
			slog.Warn("intento de crear un usuario fuera del alcance", "por", c.UserID, "rol", c.Role)
			httpx.Error(w, http.StatusForbidden, "forbidden_scope", "Solo puedes crear asesores de tu entidad.")
			return
		}
	}
	entidadCall, err := a.resolveEntidadCall(r.Context(), in.Role, in.EntidadCallID)
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	entidad, err := a.resolveEntidad(r.Context(), in.Role, in.EntidadID)
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	tienda, err := a.resolveTienda(r.Context(), in.Role, in.TiendaID, in.RegionalID)
	if err != nil {
		httpx.Internal(w, r, err)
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
	email, emailHash, emailOK, err := a.userEmail(in.Email)
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	if !emailOK {
		errs["email"] = emailRuleMessage
	}
	if tienda.field != "" {
		errs["tienda_id"] = tienda.field
	}
	if entidad.field != "" {
		errs["entidad_id"] = entidad.field
	}
	if entidadCall.field != "" {
		errs["entidad_call_id"] = entidadCall.field
	}
	if len(errs) > 0 {
		httpx.FieldErrors(w, errs)
		return
	}
	password, hash, err := newTempPassword()
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	var id int64
	err = a.pool.QueryRow(r.Context(), `
		INSERT INTO users (username, password_hash, full_name, role, tienda_id, entidad_id,
		                   must_change_password, created_by_user_id, email, email_hash, entidad_call_id)
		VALUES ($1, $2, $3, $4, $5::bigint, $6::bigint, TRUE, $7::bigint, $8, $9, $10::bigint) RETURNING id`,
		username, hash, fullName, in.Role, tienda.id, entidad.id, c.UserID, email, emailHash, entidadCall.id).Scan(&id)
	if constraint, dup := db.IsUniqueViolation(err); dup {
		httpx.FieldErrors(w, duplicateUserField(constraint))
		return
	}
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	v, err := a.scanUserView(a.pool.QueryRow(r.Context(), userViewSelect+"WHERE u.id = $1::bigint", id))
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	// La contraseña temporal se muestra una sola vez; no queda guardada en claro.
	httpx.JSON(w, http.StatusCreated, map[string]any{"user": v, "temporary_password": password})
}

// loadManaged carga el usuario destino y verifica que quien lo pide lo pueda
// administrar: que su rol sea uno de los que el rol del actor administra y que
// no sea él mismo. Si no, responde 403, sea para editarlo, activarlo,
// desactivarlo o restablecer su contraseña.
//
// Editar, desactivar y restablecer sigue centralizado en el Administrador, el
// Líder y el Back de Accesos. El Supervisor Call crea asesores de su entidad y
// los consulta, pero no los cambia: se le responde 403 antes de buscar al
// usuario, así la respuesta no dice si ese usuario existe ni de quién es.
func (a *app) loadManaged(w http.ResponseWriter, r *http.Request) (userView, bool) {
	c := auth.From(r.Context())
	if !auth.ManagesAllUsers(c.Role) {
		httpx.Error(w, http.StatusForbidden, "forbidden", onlyAccessTeamEdits)
		return userView{}, false
	}
	id, ok := httpx.PathID(w, r, "id")
	if !ok {
		return userView{}, false
	}
	v, err := a.scanUserView(a.pool.QueryRow(r.Context(), userViewSelect+"WHERE u.id = $1::bigint", id))
	if errors.Is(err, pgx.ErrNoRows) {
		httpx.Error(w, http.StatusNotFound, "not_found", "El usuario no existe.")
		return userView{}, false
	}
	if err != nil {
		httpx.Internal(w, r, err)
		return userView{}, false
	}
	if v.ID == c.UserID || !auth.CanManageRole(c.Role, v.Role) {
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
		// Email: el correo nuevo, o ausente para no cambiarlo. No se puede
		// dejar vacío.
		Email    *string `json:"email"`
		IsActive *bool   `json:"is_active"`
		// Role: el rol nuevo, o ausente para no cambiarlo. Solo lo cambia el
		// Administrador.
		Role     *string `json:"role"`
		TiendaID *int64  `json:"tienda_id"`
		// Regional elegida junto con la tienda; ver handleCreateUser.
		RegionalID *int64 `json:"regional_id"`
		// Entidad: el id de una operación, o ausente para no cambiarla. null
		// es Mixto, que solo se acepta si está activado.
		EntidadID optionalID `json:"entidad_id"`
		// Entidad de Call Center: ABAI, Emtelco, Tigo.
		EntidadCallID optionalID `json:"entidad_call_id"`
	}
	if !httpx.Decode(w, r, &in) {
		return
	}
	// Cambio de rol. Solo el Administrador, que es quien crea todos los roles:
	// si lo hiciera el Líder o el Back de Accesos podrían subir a alguien a su
	// mismo nivel. Enviar el rol que el usuario ya tiene no cambia nada.
	role := target.Role
	if in.Role != nil && *in.Role != target.Role {
		if c.Role != auth.RoleAdministrador {
			slog.Warn("intento de cambiar el rol de un usuario", "por", c.UserID, "rol", c.Role,
				"usuario", target.ID, "pedido", *in.Role)
			httpx.Error(w, http.StatusForbidden, "forbidden_role", onlyAdminChangesRole)
			return
		}
		if !auth.ValidRole(*in.Role) {
			httpx.FieldErrors(w, map[string]string{"role": "Selecciona un rol válido."})
			return
		}
		role = *in.Role
	}
	roleChanged := role != target.Role
	// La entidad y la tienda solo se tocan si la petición las trae o si cambia
	// el rol. Con el rol nuevo se validan otra vez: lo que la petición no
	// trae se conserva si el rol nuevo lo usa y se quita si no.
	tienda, entidad := assignment{id: target.TiendaID}, assignment{id: target.EntidadID}
	entidadCall := assignment{id: target.EntidadCallID}
	if in.EntidadCallID.Set || roleChanged {
		requested := in.EntidadCallID.Value
		if !in.EntidadCallID.Set && auth.RoleUsesEntidad(role) {
			requested = target.EntidadCallID
		}
		e, err := a.resolveEntidadCall(r.Context(), role, requested)
		if err != nil {
			httpx.Internal(w, r, err)
			return
		}
		entidadCall = e
	}
	switch {
	case in.TiendaID != nil || in.RegionalID != nil:
		t, err := a.resolveTienda(r.Context(), role, in.TiendaID, in.RegionalID)
		if err != nil {
			httpx.Internal(w, r, err)
			return
		}
		tienda = t
	case roleChanged && !auth.RoleNeedsTienda(role):
		tienda = assignment{}
	case roleChanged && target.TiendaID == nil:
		tienda = assignment{field: "Selecciona la tienda del usuario."}
	}
	if in.EntidadID.Set || roleChanged {
		requested := in.EntidadID.Value
		if !in.EntidadID.Set && auth.RoleUsesEntidad(role) {
			requested = target.EntidadID
		}
		e, err := a.resolveEntidad(r.Context(), role, requested)
		if err != nil {
			httpx.Internal(w, r, err)
			return
		}
		entidad = e
	}
	errs := map[string]string{}
	if tienda.field != "" {
		errs["tienda_id"] = tienda.field
	}
	if entidad.field != "" {
		errs["entidad_id"] = entidad.field
	}
	if entidadCall.field != "" {
		errs["entidad_call_id"] = entidadCall.field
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
	// El correo solo se cambia si la petición lo trae (null en la base deja
	// el que tenía).
	var email, emailHash *string
	if in.Email != nil {
		enc, hash, ok, err := a.userEmail(*in.Email)
		if err != nil {
			httpx.Internal(w, r, err)
			return
		}
		if !ok {
			errs["email"] = emailRuleMessage
		} else {
			email, emailHash = &enc, &hash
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
	//
	// El cambio de rol también revoca las sesiones: el token lleva el rol, así
	// que la persona vuelve a ingresar y entra ya con los módulos del rol
	// nuevo (y con la verificación en dos pasos, si ese rol la exige).
	var released int64
	ctx := r.Context()
	err := db.InTx(ctx, a.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `
			UPDATE users SET full_name = $2, is_active = $3, tienda_id = $4::bigint, username = $5,
			                 entidad_id = $6::bigint, entidad_call_id = $9::bigint, role = $10,
			                 email = coalesce($7::text, email), email_hash = coalesce($8::text, email_hash)
			 WHERE id = $1::bigint`,
			target.ID, fullName, isActive, tienda.id, username, entidad.id, email, emailHash, entidadCall.id, role); err != nil {
			return err
		}
		if roleChanged {
			n, err := releaseOpenGestiones(ctx, tx, target.ID)
			if err != nil {
				return err
			}
			released = n
			// El Administrador no puede quedar en la lista de exclusión de
			// la verificación en dos pasos.
			if role == auth.RoleAdministrador {
				tag, err := tx.Exec(ctx, `DELETE FROM mfa_exclusions WHERE user_id = $1::bigint`, target.ID)
				if err != nil {
					return err
				}
				if tag.RowsAffected() > 0 {
					if err := mfaAudit(ctx, tx, mfaEvent{Actor: c.UserID, Target: &target.ID, Role: &role,
						Accion: mfaExclusionQuitada, IP: httpx.ClientIP(r)}); err != nil {
						return err
					}
				}
			}
		} else if _, err := tx.Exec(ctx, `
			UPDATE solicitudes_cancelacion SET entidad_call_id = $2::bigint
			 WHERE assigned_agent_id = $1::bigint AND estado_gestion <> 'GESTIONADO'
			   AND entidad_call_id IS DISTINCT FROM $2::bigint`, target.ID, entidadCall.id); err != nil {
			return err
		}
		if isActive && !roleChanged {
			return nil
		}
		_, err := tx.Exec(ctx, `
			UPDATE user_sessions SET revoked_at = now()
			 WHERE user_id = $1::bigint AND revoked_at IS NULL`, target.ID)
		return err
	})
	if constraint, dup := db.IsUniqueViolation(err); dup {
		httpx.FieldErrors(w, duplicateUserField(constraint))
		return
	}
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	if !isActive || roleChanged {
		a.sessions.Forget()
	}
	v, err := a.scanUserView(a.pool.QueryRow(r.Context(), userViewSelect+"WHERE u.id = $1::bigint", target.ID))
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	if roleChanged {
		slog.Info("rol de usuario cambiado", "por", c.UserID, "usuario", target.ID,
			"antes", target.Role, "ahora", v.Role, "gestiones_liberadas", released)
	}
	if !sameID(target.EntidadID, v.EntidadID) {
		slog.Info("entidad de usuario cambiada", "por", c.UserID, "usuario", target.ID,
			"antes", a.entidadLabel(target.Entidad), "ahora", a.entidadLabel(v.Entidad))
	}
	// Sin la dirección en el registro: es un dato personal.
	if !sameID(target.EntidadCallID, v.EntidadCallID) {
		slog.Info("entidad de Call Center de usuario cambiada", "por", c.UserID, "usuario", target.ID,
			"antes", labelOr(target.EntidadCall, "ninguna"), "ahora", labelOr(v.EntidadCall, "ninguna"))
	}
	if !sameStr(target.Email, v.Email) {
		slog.Info("correo de usuario cambiado", "por", c.UserID, "usuario", target.ID)
	}
	if !sameID(target.TiendaID, v.TiendaID) {
		slog.Info("tienda de usuario cambiada", "por", c.UserID, "usuario", target.ID,
			"antes", labelOr(target.Tienda, "ninguna"), "ahora", labelOr(v.Tienda, "ninguna"),
			"regional", labelOr(v.Regional, "ninguna"))
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"user": v})
}

// releaseOpenGestiones devuelve a la cola las gestiones que el usuario tenía
// abiertas, porque con otro rol ya no las atiende. Hace lo mismo que la
// liberación por inactividad: la que tomó de la cola vuelve a PENDIENTE sin
// asesor y conserva su created_at, así que recupera su lugar en la cola FIFO.
// Las que tenía por retomar siguen por retomar, sin asesor: las asume otro
// asesor desde Búsqueda. Cada una queda en el historial. Devuelve cuántas
// liberó.
func releaseOpenGestiones(ctx context.Context, tx pgx.Tx, userID int64) (int64, error) {
	tag, err := tx.Exec(ctx, `
		WITH abiertas AS (
			SELECT id, estado_gestion AS antes,
			       CASE WHEN estado_gestion = 'EN_GESTION' THEN COALESCE(prev_estado, 'PENDIENTE')
			            ELSE estado_gestion END AS destino
			  FROM solicitudes_cancelacion
			 WHERE assigned_agent_id = $1::bigint AND estado_gestion IN ('EN_GESTION', 'RETOMAR')
			 FOR UPDATE),
		liberadas AS (
			UPDATE solicitudes_cancelacion s
			   SET estado_gestion = ab.destino, prev_estado = NULL, assigned_agent_id = NULL, assigned_at = NULL
			  FROM abiertas ab
			 WHERE s.id = ab.id
			RETURNING s.id)
		INSERT INTO gestion_historial (solicitud_id, agent_id, accion, estado_anterior, estado_nuevo, observacion)
		SELECT ab.id, $1::bigint, 'LIBERACION_AUTOMATICA', ab.antes, ab.destino, $2
		  FROM abiertas ab JOIN liberadas l ON l.id = ab.id`, userID, roleChangeRelease)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

func sameID(a, b *int64) bool {
	return (a == nil && b == nil) || (a != nil && b != nil && *a == *b)
}

func sameStr(a, b *string) bool {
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
	target, ok := a.loadManaged(w, r)
	if !ok {
		return
	}
	password, hash, err := newTempPassword()
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	if err := setTempPassword(r.Context(), a.pool, target.ID, hash); err != nil {
		httpx.Internal(w, r, err)
		return
	}
	a.sessions.Forget()
	httpx.JSON(w, http.StatusOK, map[string]any{
		"username": target.Username, "temporary_password": password,
	})
}

// newTempPassword genera una contraseña temporal y su hash. Se calcula antes
// de abrir una transacción, porque el hash tarda.
func newTempPassword() (password, hash string, err error) {
	password, err = tempPassword()
	if err != nil {
		return "", "", err
	}
	h, err := bcrypt.GenerateFromPassword([]byte(password), bcryptCost)
	if err != nil {
		return "", "", err
	}
	return password, string(h), nil
}

// execer es lo que comparten el pool y una transacción para ejecutar una
// sentencia.
type execer interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// setTempPassword le pone a un usuario la contraseña temporal (hash), que
// deberá cambiar al ingresar, le quita el bloqueo por intentos y le cierra las
// sesiones abiertas. Quien llama debe olvidar las sesiones recordadas
// (a.sessions.Forget) cuando el cambio quede guardado.
func setTempPassword(ctx context.Context, q execer, userID int64, hash string) error {
	_, err := q.Exec(ctx, `
		WITH upd AS (
			UPDATE users SET password_hash = $2, must_change_password = TRUE, failed_attempts = 0, locked_until = NULL
			 WHERE id = $1::bigint)
		UPDATE user_sessions SET revoked_at = now() WHERE user_id = $1::bigint AND revoked_at IS NULL`,
		userID, hash)
	return err
}
