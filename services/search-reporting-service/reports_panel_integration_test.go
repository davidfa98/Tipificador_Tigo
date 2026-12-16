package main

import (
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/davidfa98/Tipificador_Tigo/services/shared/auth"
)

// TestDashboardPanelHogar comprueba la antigüedad de la cola en tramos de 15
// minutos, la cola con semáforo, el nivel de servicio y los filtros por
// regional y tienda, sobre una regional creada solo para la prueba.
func TestDashboardPanelHogar(t *testing.T) {
	f := newFixture(t, nil)
	tigo, _ := f.operations()
	regional, tiendas := f.testRegional("Panel", 1)
	tienda := tiendas[0]
	admin := f.user(auth.RoleAdministrador, nil)
	asesor := f.user(auth.RoleAsesorCall, &tigo)

	// backdate deja la solicitud radicada hace esos minutos y, si se tomó,
	// registra la toma hace tomadaHace minutos.
	backdate := func(estado string, creadaHace, tomadaHace int) int64 {
		t.Helper()
		c := client{operacion: tigo, tienda: tienda, estado: estado}
		if tomadaHace >= 0 {
			c.asignadaA = &asesor
		}
		c = f.lead(c, admin)
		ago := func(m int) time.Time { return time.Now().Add(-time.Duration(m) * time.Minute) }
		if _, err := f.a.pool.Exec(f.ctx, `UPDATE solicitudes_cancelacion SET created_at = $2 WHERE id = $1`,
			c.id, ago(creadaHace)); err != nil {
			t.Fatal(err)
		}
		if tomadaHace >= 0 {
			if _, err := f.a.pool.Exec(f.ctx, `
				UPDATE solicitudes_cancelacion SET assigned_agent_id = $2, assigned_at = $3,
				       managed_at = CASE WHEN estado_gestion = 'GESTIONADO' THEN now() END
				 WHERE id = $1`, c.id, asesor, ago(tomadaHace)); err != nil {
				t.Fatal(err)
			}
			if _, err := f.a.pool.Exec(f.ctx, `
				INSERT INTO gestion_historial (solicitud_id, agent_id, accion, estado_anterior, estado_nuevo, created_at)
				VALUES ($1, $2, 'TOMA_MANUAL', 'PENDIENTE', 'EN_GESTION', $3)`, c.id, asesor, ago(tomadaHace)); err != nil {
				t.Fatal(err)
			}
		}
		return c.id
	}
	p5 := backdate("PENDIENTE", 5, -1)
	p20 := backdate("PENDIENTE", 20, -1)
	p70 := backdate("PENDIENTE", 70, -1)
	backdate("GESTIONADO", 40, 30)  // tomada a los 10 minutos: a tiempo
	backdate("EN_GESTION", 100, 20) // tomada a los 80 minutos: tarde

	today := time.Now().UTC().Format("2006-01-02")
	yesterday := time.Now().UTC().AddDate(0, 0, -1).Format("2006-01-02")
	tok := f.token(admin, auth.RoleAdministrador)
	q := fmt.Sprintf("/api/reports/dashboard?range=custom&desde=%s&hasta=%s&regional=%d", yesterday, today, regional)
	code, out, _ := f.get(tok, q)
	if code != http.StatusOK {
		t.Fatalf("GET %s: %d %v", q, code, out)
	}

	var buckets []float64
	for _, b := range out["antiguedad"].([]any) {
		buckets = append(buckets, b.(map[string]any)["cantidad"].(float64))
	}
	if fmt.Sprint(buckets) != "[1 1 0 0 1]" {
		t.Errorf("antiguedad = %v, want [1 1 0 0 1]", buckets)
	}

	var cola []int64
	for _, it := range out["cola_semaforo"].([]any) {
		cola = append(cola, int64(it.(map[string]any)["id"].(float64)))
	}
	if fmt.Sprint(cola) != fmt.Sprint([]int64{p70, p20, p5}) {
		t.Errorf("cola_semaforo = %v, want la más antigua primero %v", cola, []int64{p70, p20, p5})
	}

	periodo := out["periodo"].(map[string]any)
	// A tiempo: la tomada a los 10 min. Fuera: la tomada a los 80 y la que
	// lleva 70 sin tomar. Las de 5 y 20 min aún no cuentan.
	if periodo["nivel_servicio_a_tiempo"] != 1.0 || periodo["nivel_servicio_total"] != 3.0 {
		t.Errorf("nivel de servicio = %v/%v, want 1/3", periodo["nivel_servicio_a_tiempo"], periodo["nivel_servicio_total"])
	}
	if periodo["radicadas"] != 5.0 || periodo["gestionadas"] != 1.0 {
		t.Errorf("radicadas/gestionadas = %v/%v, want 5/1", periodo["radicadas"], periodo["gestionadas"])
	}
	if espera, _ := periodo["espera_segundos"].(float64); espera < 44*60 || espera > 46*60 {
		t.Errorf("espera promedio = %v s, want unos 45 min", periodo["espera_segundos"])
	}
	if sla := out["sla"].(map[string]any); sla["verde_min"] != 30.0 || sla["meta_pct"] != 80.0 {
		t.Errorf("sla = %v", sla)
	}
	var found bool
	for _, raw := range out["agentes"].([]any) {
		a := raw.(map[string]any)
		if int64(a["agent_id"].(float64)) == asesor {
			found = true
			if a["tomas_nuevas"] != 2.0 || a["tomas_a_tiempo"] != 1.0 {
				t.Errorf("tomas del asesor = %v a tiempo de %v, want 1 de 2", a["tomas_a_tiempo"], a["tomas_nuevas"])
			}
		}
	}
	if !found {
		t.Error("el asesor no aparece en el ranking")
	}

	// Filtro por tienda dentro de la regional: los mismos datos.
	if code, out, _ := f.get(tok, q+fmt.Sprintf("&tienda=%d", tienda)); code != http.StatusOK ||
		len(out["cola_semaforo"].([]any)) != 3 {
		t.Errorf("filtro por tienda: %d %v", code, out["cola_semaforo"])
	}
	// Filtros inválidos.
	for _, bad := range []string{"&producto=abc", "&tienda=999999999", "&producto=-1"} {
		if code, _, _ := f.get(tok, q+bad); code != http.StatusBadRequest {
			t.Errorf("filtro %s: %d, want 400", bad, code)
		}
	}
	if code, _, _ := f.get(tok, "/api/reports/dashboard?range=custom&desde="+today+"&hasta="+yesterday); code != http.StatusBadRequest {
		t.Errorf("rango al revés: %d, want 400", code)
	}

	// Un Supervisor Tienda no puede filtrar por una tienda fuera de su regional.
	sup := f.token(f.user(auth.RoleSupervisorTienda, nil), auth.RoleSupervisorTienda)
	if code, _, _ := f.get(sup, fmt.Sprintf("/api/reports/dashboard?tienda=%d", tienda)); code != http.StatusForbidden {
		t.Errorf("Supervisor Tienda con tienda ajena: %d, want 403", code)
	}
	if code, _, _ := f.get(sup, fmt.Sprintf("/api/reports/dashboard?regional=%d", regional)); code != http.StatusForbidden {
		t.Errorf("Supervisor Tienda con regional ajena: %d, want 403", code)
	}
}
