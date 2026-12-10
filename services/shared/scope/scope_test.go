package scope

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/davidfa98/Tipificador_Tigo/services/shared/auth"
)

func ptr(v int64) *int64 { return &v }

func str(v string) *string { return &v }

// Catálogo de la prueba: dos entidades, dos regionales y una tienda en cada
// regional.
const (
	tigo, coltel       int64 = 1, 2
	bogota, sur        int64 = 10, 11
	tiendaBog, tiendaS int64 = 20, 21
)

// usuario arma el alcance de un usuario con ese rol.
func usuario(role string, entidad *int64, tienda, regional *int64, mixto bool) Scope {
	return Scope{UserID: 7, Role: role, EntidadID: entidad, TiendaID: tienda, RegionalID: regional, Mixto: mixto}
}

// Qué solicitudes alcanza cada rol, entidad por entidad y regional por
// regional. Cada fila es una solicitud: operación, regional y tienda.
func TestSolicitudesPorRolYEntidad(t *testing.T) {
	type solicitud struct{ operacion, regional, tienda int64 }
	var (
		tigoBogota   = solicitud{tigo, bogota, tiendaBog}
		tigoSur      = solicitud{tigo, sur, tiendaS}
		coltelBogota = solicitud{coltel, bogota, tiendaBog}
		coltelSur    = solicitud{coltel, sur, tiendaS}
		todas        = []solicitud{tigoBogota, tigoSur, coltelBogota, coltelSur}
	)
	cases := []struct {
		name string
		sc   Scope
		want []solicitud
	}{
		{"Administrador: todo", usuario(auth.RoleAdministrador, nil, nil, nil, false), todas},
		{"Coordinador: todo", usuario(auth.RoleCoordinador, nil, nil, nil, false), todas},
		{"Asesor Call Tigo: solo Tigo", usuario(auth.RoleAsesorCall, ptr(tigo), nil, nil, false), []solicitud{tigoBogota, tigoSur}},
		{"Asesor Call Coltel: solo Coltel", usuario(auth.RoleAsesorCall, ptr(coltel), nil, nil, false), []solicitud{coltelBogota, coltelSur}},
		{"Supervisor Call Tigo: solo Tigo", usuario(auth.RoleSupervisorCall, ptr(tigo), nil, nil, false), []solicitud{tigoBogota, tigoSur}},
		{"Supervisor Call Coltel: solo Coltel", usuario(auth.RoleSupervisorCall, ptr(coltel), nil, nil, false), []solicitud{coltelBogota, coltelSur}},
		{"Asesor Call sin entidad, Mixto desactivado: nada", usuario(auth.RoleAsesorCall, nil, nil, nil, false), nil},
		{"Supervisor Call sin entidad, Mixto desactivado: nada", usuario(auth.RoleSupervisorCall, nil, nil, nil, false), nil},
		{"Asesor Call sin entidad, Mixto activado: todo", usuario(auth.RoleAsesorCall, nil, nil, nil, true), todas},
		{"Asesor Call Tigo con Mixto activado: sigue en Tigo", usuario(auth.RoleAsesorCall, ptr(tigo), nil, nil, true), []solicitud{tigoBogota, tigoSur}},
		{"Asesor Tienda de Bogotá: su regional", usuario(auth.RoleAsesorTienda, nil, ptr(tiendaBog), ptr(bogota), false), []solicitud{tigoBogota, coltelBogota}},
		{"Supervisor Tienda del Sur: su regional", usuario(auth.RoleSupervisorTienda, nil, ptr(tiendaS), ptr(sur), false), []solicitud{tigoSur, coltelSur}},
		{"Asesor Tienda con tienda sin regional: su tienda", usuario(auth.RoleAsesorTienda, nil, ptr(tiendaS), nil, false), []solicitud{tigoSur, coltelSur}},
		{"Asesor Tienda sin tienda: nada", usuario(auth.RoleAsesorTienda, nil, nil, nil, false), nil},
		// La entidad no cuenta para los roles de tienda ni la tienda para los de
		// Call Center, aunque el dato esté guardado.
		{"Asesor Tienda con una entidad guardada: no lo limita", usuario(auth.RoleAsesorTienda, ptr(tigo), ptr(tiendaBog), ptr(bogota), false), []solicitud{tigoBogota, coltelBogota}},
		{"Asesor Call con una tienda guardada: no lo limita", usuario(auth.RoleAsesorCall, ptr(coltel), ptr(tiendaBog), ptr(bogota), false), []solicitud{coltelBogota, coltelSur}},
		{"Usuario que ya no existe: nada", Scope{UserID: 7}, nil},
		{"Rol desconocido: nada", usuario("AUDITOR", ptr(tigo), ptr(tiendaBog), ptr(bogota), true), nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := tc.sc.Solicitudes()
			var got []solicitud
			for _, s := range todas {
				if f.Covers(s.operacion, s.regional, s.tienda) {
					got = append(got, s)
				}
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("alcanza %v, se esperaba %v", got, tc.want)
			}
			if f.None != (len(tc.want) == 0) {
				t.Errorf("None = %v con %d solicitudes al alcance", f.None, len(tc.want))
			}
			if f.All() != (len(tc.want) == len(todas)) {
				t.Errorf("All = %v con %d de %d solicitudes al alcance", f.All(), len(tc.want), len(todas))
			}
			// Quien no alcanza nada recibe una explicación; los demás, ninguna.
			if (tc.sc.Unassigned() != "") != f.None {
				t.Errorf("Unassigned = %q con None = %v", tc.sc.Unassigned(), f.None)
			}
		})
	}
}

// El filtro en SQL: solo las condiciones que aplican, numeradas desde el
// primer parámetro libre, y FALSE para quien no alcanza nada.
func TestFilterWhere(t *testing.T) {
	cases := []struct {
		name  string
		f     Filter
		alias string
		first int
		sql   string
		args  []any
		key   string
	}{
		{"sin límite", Filter{}, "s", 3, "", nil, "o*r*t*"},
		{"por entidad", Filter{OperacionID: ptr(tigo)}, "s", 3, " AND s.operacion_id = $3::bigint", []any{tigo}, "o1r*t*"},
		{"por regional", Filter{RegionalID: ptr(bogota)}, "s", 1, " AND s.regional_id = $1::bigint", []any{bogota}, "o*r10t*"},
		{"por tienda, sin alias", Filter{TiendaID: ptr(tiendaS)}, "", 2, " AND tienda_id = $2::bigint", []any{tiendaS}, "o*r*t21"},
		{"entidad y regional", Filter{OperacionID: ptr(coltel), RegionalID: ptr(sur)}, "x", 5,
			" AND x.operacion_id = $5::bigint AND x.regional_id = $6::bigint", []any{coltel, sur}, "o2r11t*"},
		{"nada", Filter{None: true, OperacionID: ptr(tigo)}, "s", 4, " AND FALSE", nil, "ninguna"},
	}
	keys := map[string]string{}
	for _, tc := range cases {
		sql, args := tc.f.Where(tc.alias, tc.first)
		if sql != tc.sql || !slices.Equal(args, tc.args) {
			t.Errorf("%s: Where = %q %v, se esperaba %q %v", tc.name, sql, args, tc.sql, tc.args)
		}
		if got := tc.f.Key(); got != tc.key {
			t.Errorf("%s: Key = %q, se esperaba %q", tc.name, got, tc.key)
		}
		// Dos alcances distintos nunca comparten la copia en caché.
		if other, dup := keys[tc.f.Key()]; dup {
			t.Errorf("%s y %s comparten la llave de caché %q", tc.name, other, tc.f.Key())
		}
		keys[tc.f.Key()] = tc.name
	}
}

// A qué usuarios administra cada rol: qué roles y de qué entidad o regional.
func TestUsuariosPorRolYAlcance(t *testing.T) {
	type persona struct {
		name                      string
		role                      string
		entidad, regional, tienda *int64
	}
	var (
		supCallTigo    = persona{"Supervisor Call Tigo", auth.RoleSupervisorCall, ptr(tigo), nil, nil}
		supTiendaBog   = persona{"Supervisor Tienda Bogotá", auth.RoleSupervisorTienda, nil, ptr(bogota), ptr(tiendaBog)}
		asesorTigo     = persona{"Asesor Call Tigo", auth.RoleAsesorCall, ptr(tigo), nil, nil}
		asesorColtel   = persona{"Asesor Call Coltel", auth.RoleAsesorCall, ptr(coltel), nil, nil}
		asesorSinEnt   = persona{"Asesor Call sin entidad", auth.RoleAsesorCall, nil, nil, nil}
		asesorBogota   = persona{"Asesor Tienda Bogotá", auth.RoleAsesorTienda, nil, ptr(bogota), ptr(tiendaBog)}
		asesorSur      = persona{"Asesor Tienda Sur", auth.RoleAsesorTienda, nil, ptr(sur), ptr(tiendaS)}
		coordinador    = persona{"Coordinador", auth.RoleCoordinador, nil, nil, nil}
		administrador  = persona{"Administrador", auth.RoleAdministrador, nil, nil, nil}
		todos          = []persona{supCallTigo, supTiendaBog, asesorTigo, asesorColtel, asesorSinEnt, asesorBogota, asesorSur, coordinador, administrador}
		supervisados   = []persona{supCallTigo, supTiendaBog, asesorTigo, asesorColtel, asesorSinEnt, asesorBogota, asesorSur}
		asesoresDeCall = []persona{asesorTigo, asesorColtel, asesorSinEnt}
	)
	cases := []struct {
		name string
		sc   Scope
		want []persona
	}{
		{"Administrador: a todos", usuario(auth.RoleAdministrador, nil, nil, nil, false), todos},
		{"Coordinador: supervisores y asesores", usuario(auth.RoleCoordinador, nil, nil, nil, false), supervisados},
		{"Supervisor Call Tigo: asesores call de Tigo", usuario(auth.RoleSupervisorCall, ptr(tigo), nil, nil, false), []persona{asesorTigo}},
		{"Supervisor Call Coltel: asesores call de Coltel", usuario(auth.RoleSupervisorCall, ptr(coltel), nil, nil, false), []persona{asesorColtel}},
		{"Supervisor Call sin entidad, Mixto desactivado: a nadie", usuario(auth.RoleSupervisorCall, nil, nil, nil, false), nil},
		{"Supervisor Call sin entidad, Mixto activado: asesores call", usuario(auth.RoleSupervisorCall, nil, nil, nil, true), asesoresDeCall},
		{"Supervisor Call Tigo con Mixto activado: sigue en Tigo", usuario(auth.RoleSupervisorCall, ptr(tigo), nil, nil, true), []persona{asesorTigo}},
		{"Supervisor Tienda Bogotá: asesores tienda de Bogotá", usuario(auth.RoleSupervisorTienda, nil, ptr(tiendaBog), ptr(bogota), false), []persona{asesorBogota}},
		{"Supervisor Tienda Sur: asesores tienda del Sur", usuario(auth.RoleSupervisorTienda, nil, ptr(tiendaS), ptr(sur), false), []persona{asesorSur}},
		{"Supervisor Tienda con tienda sin regional: los de su tienda", usuario(auth.RoleSupervisorTienda, nil, ptr(tiendaS), nil, false), []persona{asesorSur}},
		{"Supervisor Tienda sin tienda: a nadie", usuario(auth.RoleSupervisorTienda, nil, nil, nil, false), nil},
		{"Asesor Call: a nadie", usuario(auth.RoleAsesorCall, ptr(tigo), nil, nil, false), nil},
		{"Asesor Tienda: a nadie", usuario(auth.RoleAsesorTienda, nil, ptr(tiendaBog), ptr(bogota), false), nil},
		{"Usuario que ya no existe: a nadie", Scope{UserID: 7}, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			uf := tc.sc.Users()
			var got, want []string
			for _, p := range todos {
				if uf.Covers(p.role, p.entidad, p.regional, p.tienda) {
					got = append(got, p.name)
				}
			}
			for _, p := range tc.want {
				want = append(want, p.name)
			}
			if !slices.Equal(got, want) {
				t.Errorf("administra %v, se esperaba %v", got, want)
			}
			if uf.None != (len(tc.want) == 0) {
				t.Errorf("None = %v con %d usuarios al alcance", uf.None, len(tc.want))
			}
			if (tc.sc.UsersUnassigned() != "") != uf.None {
				t.Errorf("UsersUnassigned = %q con None = %v", tc.sc.UsersUnassigned(), uf.None)
			}
		})
	}
}

// El nombre de la entidad que se le muestra a cada usuario.
func TestEntityLabel(t *testing.T) {
	cases := []struct {
		sc   Scope
		want string
	}{
		{Scope{Role: auth.RoleAsesorCall, EntidadID: ptr(tigo), Entidad: str("Tigo")}, "Tigo"},
		{Scope{Role: auth.RoleSupervisorCall, EntidadID: ptr(coltel), Entidad: str("Coltel")}, "Coltel"},
		{Scope{Role: auth.RoleAsesorCall}, "Sin entidad"},
		{Scope{Role: auth.RoleAsesorCall, Mixto: true}, "Mixto"},
		{Scope{Role: auth.RoleAdministrador}, AllEntitiesLabel},
		{Scope{Role: auth.RoleCoordinador}, AllEntitiesLabel},
		{Scope{Role: auth.RoleAsesorTienda, EntidadID: ptr(tigo), Entidad: str("Tigo")}, AllEntitiesLabel},
	}
	for _, tc := range cases {
		if got := tc.sc.EntityLabel(); got != tc.want {
			t.Errorf("EntityLabel de %s (entidad %v, mixto %v) = %q, se esperaba %q", tc.sc.Role, tc.sc.Entidad, tc.sc.Mixto, got, tc.want)
		}
	}
	if NoEntityLabel(true) != "Mixto" || NoEntityLabel(false) != "Sin entidad" {
		t.Error("el nombre del usuario sin entidad depende de si Mixto está activado")
	}
}

// Mixto está desactivado mientras la variable no diga lo contrario.
func TestMixtoEnabled(t *testing.T) {
	for value, want := range map[string]bool{"": false, "false": false, "0": false, "true": true, "1": true} {
		t.Setenv(EnvMixto, value)
		if got := MixtoEnabled(); got != want {
			t.Errorf("%s=%q: MixtoEnabled = %v, se esperaba %v", EnvMixto, value, got, want)
		}
	}
}

// fakeRow y fakeQuerier simulan la lectura del usuario en la base.
type fakeRow struct {
	err  error
	scan func(dest ...any)
}

func (r fakeRow) Scan(dest ...any) error {
	if r.err != nil {
		return r.err
	}
	r.scan(dest...)
	return nil
}

type fakeQuerier struct{ row fakeRow }

func (q fakeQuerier) QueryRow(context.Context, string, ...any) pgx.Row { return q.row }

// Load toma el rol del token y la entidad, la tienda y la regional de la base.
// Un usuario que ya no existe queda sin alcance y un error de la base no se
// confunde con eso.
func TestLoad(t *testing.T) {
	ctx := context.Background()
	claims := &auth.Claims{UserID: 7, Role: auth.RoleAsesorCall}

	found := fakeQuerier{fakeRow{scan: func(dest ...any) {
		*dest[0].(**int64) = ptr(coltel)
		*dest[1].(**string) = str("Coltel")
	}}}
	sc, err := Load(ctx, found, claims, false)
	if err != nil {
		t.Fatal(err)
	}
	if sc.UserID != 7 || sc.Role != auth.RoleAsesorCall || sc.EntidadID == nil || *sc.EntidadID != coltel || sc.Mixto {
		t.Fatalf("alcance leído = %+v", sc)
	}
	if f := sc.Solicitudes(); f.OperacionID == nil || *f.OperacionID != coltel {
		t.Fatalf("filtro = %+v, se esperaba solo Coltel", f)
	}

	gone, err := Load(ctx, fakeQuerier{fakeRow{err: pgx.ErrNoRows}}, claims, true)
	if err != nil {
		t.Fatalf("un usuario que ya no existe no es un error: %v", err)
	}
	if !gone.Solicitudes().None || !gone.Users().None {
		t.Fatalf("un usuario que ya no existe no debía tener alcance: %+v", gone)
	}

	boom := errors.New("sin conexión")
	if _, err := Load(ctx, fakeQuerier{fakeRow{err: boom}}, claims, false); !errors.Is(err, boom) {
		t.Fatalf("un error de la base debía devolverse: %v", err)
	}
}
