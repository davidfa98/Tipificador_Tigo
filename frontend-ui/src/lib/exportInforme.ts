import type { Dashboard } from '../api/types';

/** Celda CSV: entre comillas si hace falta. */
function cell(v: unknown): string {
  const s = v == null ? '' : String(v);
  return /[";\n\r]/.test(s) ? `"${s.replace(/"/g, '""')}"` : s;
}

const mins = (s: number | null | undefined) => (s == null ? '' : (s / 60).toFixed(1).replace('.', ','));

/**
 * Descarga el informe como CSV para Excel: separado por punto y coma, con BOM
 * para que Excel lea bien las tildes, y una sección por tabla.
 */
export function exportDashboardCsv(d: Dashboard, rangeLabel: string) {
  const rows: unknown[][] = [];
  const section = (title: string, header: string[], body: unknown[][]) => {
    rows.push([title], header, ...body, []);
  };
  const p = d.periodo;
  section('Informe de operación', ['Periodo', 'Producto', 'Entidad', 'Operación', 'Motivo de escalamiento', 'Generado'], [
    [rangeLabel, d.producto ?? 'Todos', d.entidad_call ?? 'Todas', d.entidad ?? 'Todas', d.motivo_escalamiento ?? 'Todos',
      new Date(d.generado_en).toLocaleString('es-CO', { timeZone: 'America/Bogota' })],
  ]);
  section('Indicadores', ['Indicador', 'Valor'], [
    ['En cola', d.general.pendientes],
    ['En gestión', d.general.en_gestion],
    ['Por retomar', d.general.por_retomar],
    ['Radicadas', p.radicadas],
    ['Gestionadas', p.gestionadas],
    ['Radicación a toma (min)', mins(p.espera_segundos)],
    ['Toma a cierre (min)', mins(p.gestion_segundos)],
    ['Radicación a cierre (min)', mins(p.atencion_segundos)],
    [`Nivel de servicio (${d.sla.nivel_servicio_min} min, meta ${d.sla.meta_pct}%)`,
      p.nivel_servicio_total ? `${Math.round((p.nivel_servicio_a_tiempo / p.nivel_servicio_total) * 100)}%` : ''],
  ]);
  section('Antigüedad de la cola', ['Tramo (min)', 'Pendientes'],
    d.antiguedad.map((b) => [b.hasta_min ? `${b.desde_min}-${b.hasta_min}` : `+${b.desde_min}`, b.cantidad]));
  section('Por hora', ['Hora', 'Radicadas', 'Gestionadas'], d.por_hora.map((h) => [h.hora, h.radicadas, h.gestionadas]));
  section('Agentes', ['Agente', 'Entidad', 'Operación', 'Tomadas', 'Cerradas', 'Seguimientos', 'En gestión', 'Por retomar', 'Tiempo medio (min)', 'Tomas a tiempo', 'Tomas'],
    d.agentes.map((a) => [a.full_name, a.entidad_call ?? '', a.entidad, a.tomadas, a.cerradas, a.seguimientos, a.en_gestion, a.por_retomar,
      mins(a.promedio_gestion_segundos), a.tomas_a_tiempo, a.tomas_nuevas]));
  section('Por motivo de escalamiento', ['Motivo de escalamiento', 'Radicadas'],
    d.por_motivo_escalamiento.map((r) => [r.motivo, r.cantidad]));
  section('Por motivo de cancelación', ['Motivo', 'Cierres'], d.por_motivo.map((r) => [r.resultado, r.cantidad]));
  section('Por resultado', ['Resultado', 'Cierres'], d.por_resultado.map((r) => [r.resultado, r.cantidad]));
  section('Por tienda', ['Tienda', 'Regional', 'Registradas', 'Gestionadas', 'En cola', 'En gestión', 'Por retomar'],
    d.tiendas.map((t) => [t.tienda, t.regional, t.creadas, t.gestionadas, t.pendientes, t.en_gestion, t.por_retomar]));
  section('Cola por operación', ['Operación', 'En cola', 'En gestión', 'Por retomar', 'Asesores'],
    d.cola_por_entidad.map((e) => [e.entidad, e.pendientes, e.en_gestion, e.por_retomar, e.asesores]));

  const csv = '﻿' + rows.map((r) => r.map(cell).join(';')).join('\r\n');
  const url = URL.createObjectURL(new Blob([csv], { type: 'text/csv;charset=utf-8' }));
  const a = document.createElement('a');
  a.href = url;
  a.download = `informe-${new Date().toISOString().slice(0, 10)}.csv`;
  document.body.appendChild(a);
  a.click();
  a.remove();
  setTimeout(() => URL.revokeObjectURL(url), 1000);
}
