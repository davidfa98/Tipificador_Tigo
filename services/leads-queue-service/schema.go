package main

import (
	"context"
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
	steps := []dbschema.Step{
		dbschema.HistorialActions,
		dbschema.HabeasOptional,
		dbschema.OneOpenPerClient,
	}
	steps = append(steps, dbschema.Common()...)
	steps = append(steps, dbschema.Entities()...)
	// La primera toma la lee Informes; aquí se aplica para que el disparador
	// que la anota exista desde que este servicio empieza a tomar solicitudes,
	// sea cual sea el orden en que arranquen los servicios.
	steps = append(steps, dbschema.FirstTake)
	// Los índices de la cola y de los informes van al final: usan columnas que
	// crean los pasos anteriores. No son indispensables para arrancar.
	steps = append(steps, dbschema.Performance()...)
	return append(steps, cleanup)
}

// requiredSteps son los ajustes sin los que este servicio no puede atender:
// mientras el tratamiento de datos siga siendo obligatorio en la base no puede
// registrar solicitudes, y sin la entidad por usuario ni las columnas del
// cifrado fallarían la cola, el registro y la búsqueda de duplicados.
var requiredSteps = []string{
	dbschema.HabeasOptional.Name,
	dbschema.UserEntity.Name,
	dbschema.EncryptedData.Name,
	dbschema.EscalationReason.Name,
	dbschema.CallEntities.Name,
}

// prepareSchema aplica los ajustes al arrancar y deja reintentando en segundo
// plano los que queden pendientes. Si falta uno indispensable es mejor no
// arrancar (en un despliegue la versión anterior sigue atendiendo) que
// arrancar con el formulario o la cola rotos.
func prepareSchema(ctx context.Context, pool *pgxpool.Pool, started time.Time) error {
	return dbschema.Prepare(ctx, pool, schemaSteps(), requiredSteps, started, schemaRetryEvery)
}
