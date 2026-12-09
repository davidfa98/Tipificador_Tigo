package main

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/davidfa98/Tipificador_Tigo/services/shared/auth"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/db"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/httpx"
)

// Roles y permisos: la matriz de roles contra módulos que el Administrador
// configura desde el módulo Usuarios. Se guarda en la base (role_permissions),
// todos los servicios la validan en cada petición y cada cambio queda en el
// historial (permission_audit) con quién, cuándo y qué cambió.

// lockedCell describe una celda que no se puede configurar.
type lockedCell struct {
	Allowed bool   `json:"allowed"`
	Reason  string `json:"reason"`
}

type permissionsView struct {
	Roles   []string                         `json:"roles"`
	Modules []string                         `json:"modules"`
	Matrix  auth.Matrix                      `json:"matrix"`
	Locked  map[string]map[string]lockedCell `json:"locked"`
}

func permissionsViewOf(m auth.Matrix) permissionsView {
	v := permissionsView{Roles: auth.AllRoles, Modules: auth.AllModules, Matrix: m.Complete(),
		Locked: map[string]map[string]lockedCell{}}
	for _, role := range auth.AllRoles {
		for _, module := range auth.AllModules {
			if locked, allowed := auth.Locked(role, module); locked {
				if v.Locked[role] == nil {
					v.Locked[role] = map[string]lockedCell{}
				}
				v.Locked[role][module] = lockedCell{Allowed: allowed, Reason: auth.LockReason(role, module)}
			}
		}
	}
	return v
}

// querier es lo mínimo que se necesita de un pool o una transacción.
type querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

// readMatrix lee la matriz guardada, sin pasar por la copia en memoria.
func readMatrix(ctx context.Context, q querier) (auth.Matrix, error) {
	m := auth.DefaultMatrix()
	rows, err := q.Query(ctx, `SELECT role, module, allowed FROM role_permissions`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var role, module string
		var allowed bool
		if err := rows.Scan(&role, &module, &allowed); err != nil {
			return nil, err
		}
		if _, ok := m[role]; ok && auth.ValidModule(module) {
			m[role][module] = allowed
		}
	}
	return m, rows.Err()
}

func (a *app) handleGetPermissions(w http.ResponseWriter, r *http.Request) {
	m, err := readMatrix(r.Context(), a.pool)
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, permissionsViewOf(m))
}

type permissionChange struct {
	Role, Module  string
	Before, After bool
}

// handleUpdatePermissions guarda las casillas que cambiaron. Recibe la matriz
// completa o solo una parte: {"matrix": {"SUPERVISOR_TIENDA": {"USUARIOS": true}}}.
// Las celdas fijas no se pueden cambiar: el Administrador siempre conserva
// acceso total y los roles de tienda nunca gestionan.
func (a *app) handleUpdatePermissions(w http.ResponseWriter, r *http.Request) {
	c := auth.From(r.Context())
	var in struct {
		Matrix map[string]map[string]bool `json:"matrix"`
	}
	if !httpx.Decode(w, r, &in) {
		return
	}
	if len(in.Matrix) == 0 {
		httpx.Error(w, http.StatusBadRequest, "invalid_matrix", "Envía al menos un permiso para cambiar.")
		return
	}
	// Se validan todas las celdas antes de guardar nada.
	for role, modules := range in.Matrix {
		if !auth.ValidRole(role) {
			httpx.Error(w, http.StatusBadRequest, "invalid_matrix", fmt.Sprintf("El rol %q no existe.", role))
			return
		}
		for module, allowed := range modules {
			if !auth.ValidModule(module) {
				httpx.Error(w, http.StatusBadRequest, "invalid_matrix", fmt.Sprintf("El módulo %q no existe.", module))
				return
			}
			if locked, fixed := auth.Locked(role, module); locked && allowed != fixed {
				httpx.Error(w, http.StatusUnprocessableEntity, "locked_permission", auth.LockReason(role, module))
				return
			}
		}
	}

	ctx := r.Context()
	var changes []permissionChange
	var updated auth.Matrix
	err := db.InTx(ctx, a.pool, func(tx pgx.Tx) error {
		// Dos administradores guardando a la vez pasan de uno en uno, para que
		// el historial registre el valor anterior correcto.
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('tipificador:permisos', 0))`); err != nil {
			return err
		}
		current, err := readMatrix(ctx, tx)
		if err != nil {
			return err
		}
		changes = changes[:0]
		for role, modules := range in.Matrix {
			for module, allowed := range modules {
				if locked, _ := auth.Locked(role, module); locked || current[role][module] == allowed {
					continue
				}
				changes = append(changes, permissionChange{Role: role, Module: module, Before: current[role][module], After: allowed})
				current[role][module] = allowed
			}
		}
		// Orden estable, para que el historial se lea igual que la matriz.
		sort.Slice(changes, func(i, j int) bool {
			if changes[i].Role != changes[j].Role {
				return roleOrder(changes[i].Role) < roleOrder(changes[j].Role)
			}
			return moduleOrder(changes[i].Module) < moduleOrder(changes[j].Module)
		})
		for _, ch := range changes {
			if _, err := tx.Exec(ctx, `
				INSERT INTO role_permissions (role, module, allowed, updated_by_user_id, updated_at)
				VALUES ($1, $2, $3::boolean, $4::bigint, now())
				ON CONFLICT (role, module) DO UPDATE
				   SET allowed = EXCLUDED.allowed, updated_by_user_id = EXCLUDED.updated_by_user_id,
				       updated_at = EXCLUDED.updated_at`,
				ch.Role, ch.Module, ch.After, c.UserID); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `
				INSERT INTO permission_audit (changed_by_user_id, role, module, allowed_before, allowed_after)
				VALUES ($1::bigint, $2, $3, $4::boolean, $5::boolean)`,
				c.UserID, ch.Role, ch.Module, ch.Before, ch.After); err != nil {
				return err
			}
		}
		updated = current
		return nil
	})
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	// Este servicio aplica el cambio de inmediato; los demás lo toman de la
	// base en unos segundos (PERMISSIONS_CACHE_SECONDS).
	a.perms.Invalidate()
	for _, ch := range changes {
		slog.Info("permiso cambiado", "por", c.UserID, "rol", ch.Role, "modulo", ch.Module, "antes", ch.Before, "ahora", ch.After)
	}
	view := permissionsViewOf(updated)
	httpx.JSON(w, http.StatusOK, map[string]any{
		"roles": view.Roles, "modules": view.Modules, "matrix": view.Matrix, "locked": view.Locked,
		"changes": len(changes),
	})
}

func roleOrder(role string) int {
	for i, r := range auth.AllRoles {
		if r == role {
			return i
		}
	}
	return len(auth.AllRoles)
}

func moduleOrder(module string) int {
	for i, m := range auth.AllModules {
		if m == module {
			return i
		}
	}
	return len(auth.AllModules)
}

type auditEntry struct {
	ID            int64     `json:"id"`
	ChangedByID   int64     `json:"changed_by_user_id"`
	ChangedBy     string    `json:"changed_by"`
	Role          string    `json:"role"`
	Module        string    `json:"module"`
	AllowedBefore bool      `json:"allowed_before"`
	AllowedAfter  bool      `json:"allowed_after"`
	CreatedAt     time.Time `json:"created_at"`
}

// handlePermissionsAudit entrega el historial de cambios de permisos, del más
// reciente al más antiguo, paginado.
func (a *app) handlePermissionsAudit(w http.ResponseWriter, r *http.Request) {
	page := queryInt(r, "page", 1)
	pageSize := min(queryInt(r, "page_size", 20), 100)
	var total int64
	if err := a.pool.QueryRow(r.Context(), `SELECT count(*) FROM permission_audit`).Scan(&total); err != nil {
		httpx.Internal(w, r, err)
		return
	}
	items := []auditEntry{}
	rows, err := a.pool.Query(r.Context(), `
		SELECT p.id, p.changed_by_user_id, u.full_name, p.role, p.module, p.allowed_before, p.allowed_after, p.created_at
		  FROM permission_audit p JOIN users u ON u.id = p.changed_by_user_id
		 ORDER BY p.created_at DESC, p.id DESC
		 LIMIT $1::int OFFSET $2::bigint`, pageSize, int64(page-1)*int64(pageSize))
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	defer rows.Close()
	for rows.Next() {
		var e auditEntry
		if err := rows.Scan(&e.ID, &e.ChangedByID, &e.ChangedBy, &e.Role, &e.Module, &e.AllowedBefore,
			&e.AllowedAfter, &e.CreatedAt); err != nil {
			httpx.Internal(w, r, err)
			return
		}
		items = append(items, e)
	}
	if err := rows.Err(); err != nil {
		httpx.Internal(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"items": items, "total": total, "page": page, "page_size": pageSize})
}
