// Package db crea el pool de conexiones a PostgreSQL (Supabase).
package db

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/davidfa98/Tipificador_Tigo/services/shared/config"
)

// Connect abre el pool. Está pensado para el pooler de Supabase en modo
// transacción (puerto 6543), que no admite sentencias preparadas con nombre:
// por eso el modo de ejecución por defecto es "exec".
func Connect(ctx context.Context) (*pgxpool.Pool, error) {
	url, err := config.Must("DATABASE_URL")
	if err != nil {
		return nil, err
	}
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, fmt.Errorf("DATABASE_URL inválida: %w", err)
	}
	// En producción la conexión a la base va siempre cifrada (sslmode=require).
	if config.Bool("DB_REQUIRE_TLS", false) && !alwaysTLS(cfg.ConnConfig) {
		return nil, errors.New("DB_REQUIRE_TLS está activo y DATABASE_URL no obliga a cifrar la conexión: agrega ?sslmode=require")
	}
	cfg.MaxConns = int32(config.Int("DB_MAX_CONNS", 5))
	cfg.MinConns = 0
	cfg.MaxConnIdleTime = 5 * time.Minute
	cfg.MaxConnLifetime = 30 * time.Minute
	cfg.HealthCheckPeriod = time.Minute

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
	pingCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := pool.Ping(pingCtx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("no se pudo conectar a la base de datos: %w", err)
	}
	return pool, nil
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
