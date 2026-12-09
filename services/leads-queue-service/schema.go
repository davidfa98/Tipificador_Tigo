package main

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/davidfa98/Tipificador_Tigo/services/shared/dbschema"
)

const (
	// Tiempo que el servicio debe llevar en ejecución antes de borrar lo que la
	// versión anterior todavía usa (las columnas y la tabla del tratamiento de
	// datos). Para entonces el despliegue ya terminó y no hay vuelta atrás.
	schemaCleanupAfter = 30 * time.Minute
	// Cada cuánto se reintenta un ajuste del esquema que quedó pendiente.
	schemaRetryEvery = time.Minute
)

// schemaSteps son los ajustes que dejan una base creada con una versión
// anterior como la espera este servicio. En una base al día no cambian nada.
func schemaSteps() []dbschema.Step {
	cleanup := dbschema.DropHabeas
	cleanup.After = schemaCleanupAfter
	return []dbschema.Step{
		dbschema.HistorialActions,
		dbschema.HabeasOptional,
		dbschema.OneOpenPerClient,
		cleanup,
	}
}

// prepareSchema aplica los ajustes al arrancar y deja reintentando en segundo
// plano los que queden pendientes. Solo uno es indispensable: mientras el
// tratamiento de datos siga siendo obligatorio en la base, esta versión no
// puede registrar solicitudes, así que es mejor no arrancar (en un despliegue
// la versión anterior sigue atendiendo) que arrancar con el formulario roto.
func prepareSchema(ctx context.Context, pool *pgxpool.Pool, started time.Time) error {
	pending := dbschema.Apply(ctx, pool, schemaSteps(), time.Since(started))
	for _, st := range pending {
		if st.Name == dbschema.HabeasOptional.Name {
			return errors.New("la base de datos no está lista para esta versión: revisa el error anterior " +
				"(¿se ejecutó database/schema.sql? ¿el usuario de DATABASE_URL es el dueño de las tablas?)")
		}
	}
	go dbschema.Maintain(ctx, pool, pending, started, schemaRetryEvery)
	return nil
}
