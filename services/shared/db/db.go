// Package db crea el pool de conexiones a PostgreSQL.
package db

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/davidfa98/Tipificador_Tigo/services/shared/config"
)

// connectTimeout es el tiempo máximo para abrir una conexión nueva. Si la base
// no responde (un reinicio o un cambio de nodo), la petición falla rápido en
// lugar de quedarse colgada.
const connectTimeout = 10 * time.Second

// Connect abre el pool. Está pensado para un pooler en modo transacción
// (PgBouncer, que es el "connection pool" de la base gestionada de
// DigitalOcean), que no admite sentencias preparadas con nombre: por eso el
// modo de ejecución por defecto es "exec". También sirve con conexión directa.
func Connect(ctx context.Context) (*pgxpool.Pool, error) {
	dsn, err := config.Must("DATABASE_URL")
	if err != nil {
		return nil, err
	}
	cfg, forced, err := parseConfig(dsn, config.Bool("DB_REQUIRE_TLS", false))
	if err != nil {
		return nil, err
	}
	if forced {
		slog.Warn("DB_REQUIRE_TLS está activo y DATABASE_URL no obligaba a cifrar: se usa sslmode=require")
	}
	cfg.MaxConns = int32(config.Int("DB_MAX_CONNS", 5))
	cfg.MinConns = 0
	cfg.MaxConnIdleTime = 5 * time.Minute
	// Las conexiones se renuevan cada media hora, repartidas en el tiempo para
	// que todas las copias del servicio no las reabran a la vez.
	cfg.MaxConnLifetime = 30 * time.Minute
	cfg.MaxConnLifetimeJitter = 5 * time.Minute
	cfg.HealthCheckPeriod = time.Minute
	if cfg.ConnConfig.ConnectTimeout == 0 {
		cfg.ConnConfig.ConnectTimeout = connectTimeout
	}

	switch config.Get("DB_EXEC_MODE", "exec") {
	case "simple":
		cfg.ConnConfig.DefaultQueryExecMode = pgx.QueryExecModeSimpleProtocol
	case "cache_statement":
		// Solo para conexión directa o pooler en modo sesión.
		cfg.ConnConfig.DefaultQueryExecMode = pgx.QueryExecModeCacheStatement
	default:
		cfg.ConnConfig.DefaultQueryExecMode = pgx.QueryExecModeExec
	}

	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, err
	}
	pingCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if err := pool.Ping(pingCtx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("no se pudo conectar a la base de datos: %w", err)
	}
	return pool, nil
}

// parseConfig interpreta DATABASE_URL. Con requireTLS la conexión queda
// siempre cifrada: si la cadena no lo obliga (no trae sslmode, o trae disable,
// allow o prefer) se aplica sslmode=require, y forced lo avisa. Así el
// servicio nunca habla en claro con la base en producción, venga la cadena
// escrita a mano o entregada por la plataforma. Los modos más estrictos
// (verify-ca, verify-full) se respetan.
func parseConfig(connString string, requireTLS bool) (cfg *pgxpool.Config, forced bool, err error) {
	if strings.HasPrefix(connString, "${") {
		// App Platform deja el texto tal cual cuando no puede resolver la
		// variable: la base no está conectada a la app con ese nombre, o el
		// pool de conexiones no existe.
		return nil, false, fmt.Errorf("DATABASE_URL quedó sin reemplazar (%s): revisa que la base esté conectada a la app y que el nombre del componente y el del pool de conexiones coincidan con los de la variable", connString)
	}
	cfg, err = pgxpool.ParseConfig(connString)
	if err != nil {
		return nil, false, invalidURL(err)
	}
	if !requireTLS || alwaysTLS(cfg.ConnConfig) {
		return cfg, false, nil
	}
	cfg, err = pgxpool.ParseConfig(withSSLModeRequire(connString))
	if err != nil {
		return nil, false, invalidURL(err)
	}
	if !alwaysTLS(cfg.ConnConfig) {
		return nil, false, errors.New("DB_REQUIRE_TLS está activo y no se pudo obligar el cifrado de la conexión: agrega ?sslmode=require a DATABASE_URL")
	}
	return cfg, true, nil
}

// invalidURL describe una DATABASE_URL que no se pudo interpretar. El detalle
// de pgx ya oculta la contraseña.
func invalidURL(err error) error {
	return fmt.Errorf("DATABASE_URL inválida: %w", err)
}

// withSSLModeRequire devuelve la cadena de conexión con sslmode=require, en
// cualquiera de sus dos formatos: URL (postgres://...) o pares clave=valor.
func withSSLModeRequire(connString string) string {
	if strings.HasPrefix(connString, "postgres://") || strings.HasPrefix(connString, "postgresql://") {
		u, err := url.Parse(connString)
		if err != nil {
			return connString
		}
		q := u.Query()
		q.Set("sslmode", "require")
		u.RawQuery = q.Encode()
		return u.String()
	}
	// En el formato clave=valor gana la última aparición de la clave.
	return connString + " sslmode=require"
}

// alwaysTLS indica si la conexión solo puede establecerse cifrada: ni el
// intento principal ni los de respaldo (sslmode=prefer o allow) van en claro.
func alwaysTLS(cc *pgx.ConnConfig) bool {
	if cc.TLSConfig == nil {
		return false
	}
	for _, fb := range cc.Fallbacks {
		if fb.TLSConfig == nil {
			return false
		}
	}
	return true
}

// IsUniqueViolation indica si el error es una violación de unicidad y devuelve
// el nombre de la restricción o índice.
func IsUniqueViolation(err error) (string, bool) {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return pgErr.ConstraintName, true
	}
	return "", false
}

// IsCheckViolation indica si el error es una violación de una restricción CHECK.
func IsCheckViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23514"
}

// InTx ejecuta fn dentro de una transacción.
func InTx(ctx context.Context, pool *pgxpool.Pool, fn func(tx pgx.Tx) error) error {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck // sin efecto tras Commit
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
