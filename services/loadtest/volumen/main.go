// Command volumen llena la base con un volumen grande de solicitudes ya
// gestionadas y su historial, para medir cómo responde la plataforma cuando
// los datos crecen (por ejemplo, 100 veces lo de hoy).
//
// NO lo corras con la plataforma en operación: es para un entorno local o de
// pruebas. Todo lo que crea queda a nombre de los usuarios de carga de
// ../usuarios.sql, así que ../limpiar.sql lo borra completo.
//
// Los datos son inventados y se guardan igual que los reales: el documento y
// los teléfonos cifrados con DATA_ENCRYPTION_KEY y con su huella, repartidos
// entre las operaciones, las regionales, las tiendas y los productos activos
// del catálogo. Ver README.md de la carpeta loadtest.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"math/rand/v2"
	"os"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/davidfa98/Tipificador_Tigo/services/shared/pii"
)

type options struct {
	solicitudes int
	historial   int
	days        int
	pendientes  float64
	retomar     float64
	batch       int
}

type catalog struct {
	id               int64
	parent           *int64
	estadoResultante *string
}

type person struct {
	id      int64
	tienda  *int64
	entidad *int64
}

type world struct {
	tiendas     []catalog // con su regional en parent
	operaciones []catalog
	productos   []catalog
	tiposDoc    []catalog
	cierran     []catalog // resultados que dejan GESTIONADO
	retoman     []catalog // resultados que dejan RETOMAR
	motivos     []catalog
	// asesores de tienda por tienda y asesores de call por operación
	tienda map[int64][]person
	call   map[int64][]person
}

func main() {
	var opt options
	flag.IntVar(&opt.solicitudes, "solicitudes", 200_000, "solicitudes que se crean")
	flag.IntVar(&opt.historial, "historial", 1_000_000, "registros de historial que se crean en total (mínimo 3 por solicitud)")
	flag.IntVar(&opt.days, "dias", 180, "días hacia atrás en los que se reparten las solicitudes")
	flag.Float64Var(&opt.pendientes, "pendientes", 0.03, "parte de las solicitudes que queda en la cola (0 a 1)")
	flag.Float64Var(&opt.retomar, "retomar", 0.015, "parte de las solicitudes que queda por retomar (0 a 1)")
	flag.IntVar(&opt.batch, "lote", 10_000, "solicitudes por lote")
	confirm := flag.Bool("sin-operacion", false, "confirma que la plataforma NO está en operación con datos reales")
	flag.Parse()
	if !*confirm {
		fail("Agrega -sin-operacion para confirmar que esta base no es la de la operación real: se llenará con datos de mentira.")
	}
	if opt.solicitudes <= 0 || opt.batch <= 0 || opt.days <= 0 {
		fail("-solicitudes, -lote y -dias deben ser mayores que cero.")
	}
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		fail("Falta la variable DATABASE_URL (conexión directa a la base, no la del pool de conexiones).")
	}
	cipher, err := pii.FromEnv()
	if err != nil {
		fail(err.Error())
	}
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		fail("No se pudo conectar a la base: " + err.Error())
	}
	defer conn.Close(ctx)

	w, err := load(ctx, conn)
	if err != nil {
		fail(err.Error())
	}
	start := time.Now()
	nSol, nHist, err := fill(ctx, conn, cipher, w, opt)
	if err != nil {
		fail("No se pudo cargar el volumen: " + err.Error())
	}
	if _, err := conn.Exec(ctx, `ANALYZE solicitudes_cancelacion; ANALYZE gestion_historial`); err != nil {
		fail("No se pudieron actualizar las estadísticas: " + err.Error())
	}
	fmt.Printf("Listo en %s: %d solicitudes y %d registros de historial.\n",
		time.Since(start).Round(time.Second), nSol, nHist)
	fmt.Println("Para borrarlo todo: ejecuta services/loadtest/limpiar.sql")
}

func fail(msg string) {
	fmt.Fprintln(os.Stderr, msg)
	os.Exit(1)
}

// load lee los catálogos activos y los usuarios de carga.
func load(ctx context.Context, conn *pgx.Conn) (*world, error) {
	w := &world{tienda: map[int64][]person{}, call: map[int64][]person{}}
	rows, err := conn.Query(ctx, `
		SELECT id, catalog_type, parent_id, estado_resultante
		  FROM catalog_items WHERE is_active ORDER BY catalog_type, sort_order, id`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var c catalog
		var t string
		if err := rows.Scan(&c.id, &t, &c.parent, &c.estadoResultante); err != nil {
			return nil, err
		}
		switch t {
		case "TIENDA":
			if c.parent != nil {
				w.tiendas = append(w.tiendas, c)
			}
		case "OPERACION":
			w.operaciones = append(w.operaciones, c)
		case "PRODUCTO":
			w.productos = append(w.productos, c)
		case "TIPO_DOCUMENTO":
			w.tiposDoc = append(w.tiposDoc, c)
		case "MOTIVO_CANCELACION":
			w.motivos = append(w.motivos, c)
		case "RESULTADO_GESTION":
			if c.estadoResultante != nil && *c.estadoResultante == "RETOMAR" {
				w.retoman = append(w.retoman, c)
			} else if c.estadoResultante != nil {
				w.cierran = append(w.cierran, c)
			}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(w.tiendas) == 0 || len(w.operaciones) == 0 || len(w.productos) == 0 || len(w.tiposDoc) == 0 ||
		len(w.cierran) == 0 || len(w.retoman) == 0 || len(w.motivos) == 0 {
		return nil, errors.New("faltan catálogos activos: ejecuta antes database/seed_catalogs.sql")
	}

	rows, err = conn.Query(ctx, `
		SELECT id, role, tienda_id, entidad_id FROM users
		 WHERE username ~ '^77[12]00[0-9]{5}$' AND is_active ORDER BY id`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var p person
		var role string
		if err := rows.Scan(&p.id, &role, &p.tienda, &p.entidad); err != nil {
			return nil, err
		}
		switch {
		case role == "ASESOR_TIENDA" && p.tienda != nil:
			w.tienda[*p.tienda] = append(w.tienda[*p.tienda], p)
		case role == "ASESOR_CALL" && p.entidad != nil:
			w.call[*p.entidad] = append(w.call[*p.entidad], p)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, t := range w.tiendas {
		if len(w.tienda[t.id]) == 0 {
			return nil, errors.New("faltan los usuarios de carga: ejecuta antes services/loadtest/usuarios.sql")
		}
	}
	for _, o := range w.operaciones {
		if len(w.call[o.id]) == 0 {
			return nil, errors.New("faltan los usuarios de carga: ejecuta antes services/loadtest/usuarios.sql")
		}
	}
	return w, nil
}

var (
	nombres = []string{"MARIA", "JOSE", "LUIS", "ANA", "CARLOS", "JUAN", "LAURA", "ANDRES", "DIANA", "JORGE",
		"PAOLA", "CAMILO", "SANDRA", "DAVID", "CLAUDIA", "FELIPE", "MONICA", "SERGIO", "NATALIA", "OSCAR",
		"ADRIANA", "FERNANDO", "CAROLINA", "RICARDO", "PATRICIA", "DANIEL", "LILIANA", "MIGUEL", "ANGELA",
		"JAVIER", "GLORIA", "ALEJANDRO", "MARTHA", "SEBASTIAN", "VALENTINA", "SANTIAGO", "LUZ", "HERNAN",
		"YOLANDA", "EDWIN", "BEATRIZ", "WILSON", "ROSA", "NELSON", "ESPERANZA", "FABIAN", "TATIANA", "IVAN"}
	apellidos = []string{"RODRIGUEZ", "GOMEZ", "GONZALEZ", "MARTINEZ", "GARCIA", "LOPEZ", "HERNANDEZ", "SANCHEZ",
		"RAMIREZ", "PEREZ", "DIAZ", "MUÑOZ", "ROJAS", "MORENO", "JIMENEZ", "TORRES", "VARGAS", "CASTRO",
		"GUTIERREZ", "ORTIZ", "ALVAREZ", "RUIZ", "SUAREZ", "ROMERO", "HERRERA", "MEDINA", "CASTILLO", "VALENCIA",
		"CARDONA", "RESTREPO", "OSORIO", "MEJIA", "GIRALDO", "ZAPATA", "RIOS", "QUINTERO", "ARIAS", "PEÑA",
		"MENDOZA", "CORTES", "GUERRERO", "MOLINA", "SALAZAR", "BELTRAN", "PARRA", "CARDENAS", "ACOSTA", "LEON"}
	avances = []string{"Cliente pide que lo llamen mas tarde.", "Se explica la oferta de retencion.",
		"Cliente consulta con su familia antes de decidir.", "Se valida la titularidad de la linea.",
		"Cliente revisa la factura del ultimo mes.", "Se ofrece cambio de plan."}
	cierres = []string{"Se confirma la cancelacion del servicio con el titular.", "Cliente acepta la oferta y conserva el servicio.",
		"Cliente decide no cancelar por ahora.", "El numero no corresponde al titular.",
		"Se gestiona la solicitud y se informa el plazo al cliente."}
)

func pick[T any](items []T) T { return items[rand.IntN(len(items))] }

func nombre() string {
	return pick(nombres) + " " + pick(nombres) + " " + pick(apellidos) + " " + pick(apellidos)
}

func telefono() string { return fmt.Sprintf("3%09d", rand.Int64N(1_000_000_000)) }

type evento struct {
	solicitud         int64
	agente            *int64
	accion            string
	anterior          *string
	nuevo             string
	resultado, motivo *int64
	observacion       *string
	cuando            time.Time
}

func ptr[T any](v T) *T { return &v }

// fill crea las solicitudes y su historial por lotes.
func fill(ctx context.Context, conn *pgx.Conn, cipher *pii.Cipher, w *world, opt options) (int, int, error) {
	// Rango de ids reservado para esta carga.
	var first int64
	if err := conn.QueryRow(ctx, `
		SELECT setval(pg_get_serial_sequence('solicitudes_cancelacion', 'id'),
		              nextval(pg_get_serial_sequence('solicitudes_cancelacion', 'id')) + $1::bigint) - $1::bigint`,
		opt.solicitudes).Scan(&first); err != nil {
		return 0, 0, err
	}
	// Los documentos de cada corrida no se repiten con los de otra.
	docBase := 100_000_000 + rand.Int64N(800_000_000)
	now := time.Now()
	span := time.Duration(opt.days) * 24 * time.Hour
	// Toda solicitud tiene su creación, y las que ya no están en la cola, la
	// toma y el cierre. Lo que falte para llegar al total pedido se reparte
	// entre esas como avances.
	tomadas := float64(opt.solicitudes) * (1 - opt.pendientes)
	extraPer := max(0, (float64(opt.historial)-float64(opt.solicitudes)-2*tomadas)/tomadas)

	// Un asesor solo puede tener una solicitud EN_GESTION a la vez.
	enGestion := map[int64]bool{}
	var busy []int64
	if err := conn.QueryRow(ctx, `
		SELECT COALESCE(array_agg(assigned_agent_id), '{}') FROM solicitudes_cancelacion
		 WHERE estado_gestion = 'EN_GESTION'`).Scan(&busy); err != nil {
		return 0, 0, err
	}
	for _, id := range busy {
		enGestion[id] = true
	}

	nSol, nHist := 0, 0
	for from := 0; from < opt.solicitudes; from += opt.batch {
		to := min(from+opt.batch, opt.solicitudes)
		var sols [][]any
		var hist []evento
		for i := from; i < to; i++ {
			id := first + int64(i)
			// Las más antiguas primero: el id y la fecha crecen juntos, como en
			// la operación real.
			created := now.Add(-span + time.Duration(float64(span)*float64(i)/float64(opt.solicitudes)))
			tienda := pick(w.tiendas)
			operacion := pick(w.operaciones)
			creador := pick(w.tienda[tienda.id])
			agente := pick(w.call[operacion.id])
			doc := fmt.Sprintf("%d", docBase+int64(i))
			tel1, qr := telefono(), telefono()
			var tel2 *string
			if rand.IntN(10) < 3 {
				tel2 = ptr(telefono())
			}
			docEnc, err := cipher.Encrypt(pii.Document, doc)
			if err != nil {
				return nSol, nHist, err
			}
			tel1Enc, err := cipher.Encrypt(pii.Phone, tel1)
			if err != nil {
				return nSol, nHist, err
			}
			tel2Enc, err := cipher.EncryptPtr(pii.Phone, tel2)
			if err != nil {
				return nSol, nHist, err
			}
			qrEnc, err := cipher.Encrypt(pii.Phone, qr)
			if err != nil {
				return nSol, nHist, err
			}

			// Estado final. Las abiertas son las más recientes: lo viejo ya se gestionó.
			estado := "GESTIONADO"
			edad := float64(opt.solicitudes-i) / float64(opt.solicitudes)
			switch r := rand.Float64(); {
			case edad < 0.25 && r < opt.pendientes*4:
				estado = "PENDIENTE"
			case edad < 0.25 && r < (opt.pendientes+opt.retomar)*4:
				estado = "RETOMAR"
			case edad < 0.02 && !enGestion[agente.id] && rand.IntN(8) == 0:
				estado = "EN_GESTION"
				enGestion[agente.id] = true
			}

			add := func(accion string, agent *int64, anterior *string, nuevo string, res, mot *int64, obs *string, at time.Time) {
				hist = append(hist, evento{solicitud: id, agente: agent, accion: accion, anterior: anterior, nuevo: nuevo,
					resultado: res, motivo: mot, observacion: obs, cuando: at})
			}
			add("CREACION", &creador.id, nil, "PENDIENTE", nil, nil, ptr("Solicitud registrada en tienda"), created)

			var assignedAgent *int64
			var assignedAt, lastActivity, managedAt, primeraToma *time.Time
			var resultado, motivo *int64
			var observaciones, prev *string
			if estado != "PENDIENTE" {
				// Toma entre unos minutos y un día después del registro.
				at := created.Add(time.Duration(5+rand.IntN(24*60)) * time.Minute)
				if at.After(now) {
					at = created.Add(time.Minute)
				}
				toma := "TOMA_AUTOMATICA"
				if rand.IntN(4) == 0 {
					toma = "TOMA_MANUAL"
				}
				add(toma, &agente.id, ptr("PENDIENTE"), "EN_GESTION", nil, nil, nil, at)
				// La primera toma va ya en la solicitud: el disparador del historial
				// la encuentra puesta y no vuelve a escribir cada solicitud.
				assignedAgent, assignedAt, primeraToma = &agente.id, ptr(at), ptr(at)
				// Avances: en promedio extraPer por solicitud.
				n := int(extraPer)
				if rand.Float64() < extraPer-float64(n) {
					n++
				}
				for k := 0; k < n; k++ {
					at = at.Add(time.Duration(1+rand.IntN(4)) * time.Minute)
					obs := pick(avances)
					add("ACTUALIZACION", &agente.id, ptr("EN_GESTION"), "EN_GESTION", nil, nil, &obs, at)
					observaciones = &obs
				}
				at = at.Add(time.Duration(2+rand.IntN(10)) * time.Minute)
				switch estado {
				case "GESTIONADO":
					res := pick(w.cierran)
					obs := pick(cierres)
					resultado, observaciones, managedAt = &res.id, &obs, ptr(at)
					if rand.IntN(2) == 0 {
						motivo = ptr(pick(w.motivos).id)
					}
					add("CIERRE", &agente.id, ptr("EN_GESTION"), "GESTIONADO", resultado, motivo, &obs, at)
					lastActivity = ptr(at)
				case "RETOMAR":
					res := pick(w.retoman)
					obs := "No se logra contacto con el cliente. Se intenta de nuevo."
					resultado, observaciones = &res.id, &obs
					add("SEGUIMIENTO", &agente.id, ptr("EN_GESTION"), "RETOMAR", resultado, nil, &obs, at)
					lastActivity = ptr(at)
				case "EN_GESTION":
					prev = ptr("PENDIENTE")
					// Recién tomada: no la suelta la liberación por inactividad.
					assignedAt, lastActivity = ptr(now), ptr(now)
				}
			}
			sols = append(sols, []any{id, *tienda.parent, tienda.id, operacion.id, pick(w.productos).id, nombre(),
				pick(w.tiposDoc).id, docEnc, cipher.Index(pii.Document, doc), tel1Enc, cipher.Index(pii.Phone, tel1),
				tel2Enc, cipher.IndexPtr(pii.Phone, tel2), qrEnc, cipher.Index(pii.Phone, qr), estado, prev,
				assignedAgent, assignedAt, lastActivity, managedAt, primeraToma, resultado, motivo, observaciones,
				creador.id, created, created})
		}

		tx, err := conn.Begin(ctx)
		if err != nil {
			return nSol, nHist, err
		}
		if _, err := tx.CopyFrom(ctx, pgx.Identifier{"solicitudes_cancelacion"}, []string{
			"id", "regional_id", "tienda_id", "operacion_id", "producto_id", "nombre_cliente", "tipo_documento_id",
			"numero_documento", "numero_documento_hash", "numero_contacto_1", "numero_contacto_1_hash",
			"numero_contacto_2", "numero_contacto_2_hash", "numero_qr", "numero_qr_hash", "estado_gestion",
			"prev_estado", "assigned_agent_id", "assigned_at", "last_activity_at", "managed_at", "primera_toma_at",
			"resultado_id", "motivo_id", "observaciones_gestion", "created_by_user_id", "created_at", "updated_at",
		}, pgx.CopyFromRows(sols)); err != nil {
			_ = tx.Rollback(ctx)
			return nSol, nHist, err
		}
		if _, err := tx.CopyFrom(ctx, pgx.Identifier{"gestion_historial"}, []string{
			"solicitud_id", "agent_id", "accion", "estado_anterior", "estado_nuevo", "resultado_id", "motivo_id",
			"observacion", "created_at",
		}, pgx.CopyFromSlice(len(hist), func(i int) ([]any, error) {
			e := hist[i]
			return []any{e.solicitud, e.agente, e.accion, e.anterior, e.nuevo, e.resultado, e.motivo, e.observacion, e.cuando}, nil
		})); err != nil {
			_ = tx.Rollback(ctx)
			return nSol, nHist, err
		}
		if err := tx.Commit(ctx); err != nil {
			return nSol, nHist, err
		}
		nSol += len(sols)
		nHist += len(hist)
		fmt.Printf("\r%s solicitudes, %s de historial", miles(nSol), miles(nHist))
	}
	fmt.Println()
	return nSol, nHist, nil
}

// miles escribe el número con puntos de miles.
func miles(n int) string {
	s := fmt.Sprint(n)
	var parts []string
	for len(s) > 3 {
		parts = append([]string{s[len(s)-3:]}, parts...)
		s = s[:len(s)-3]
	}
	return strings.Join(append([]string{s}, parts...), ".")
}
