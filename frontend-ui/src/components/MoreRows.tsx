import { useState } from 'react';
import { Button, Table } from 'semantic-ui-react';

/** Filas que se muestran de entrada en una tabla larga. */
export const ROWS_STEP = 100;

/**
 * Limita cuántas filas pinta una tabla que puede crecer con la operación (un
 * renglón por asesor o por tienda). Con pocas filas no cambia nada; con
 * cientos, la pantalla sigue liviana, sobre todo en celular, y el resto se
 * abre con un clic.
 */
export function useRowLimit<T>(rows: T[] | undefined, step = ROWS_STEP) {
  const [limit, setLimit] = useState(step);
  const all = rows ?? [];
  const visible = all.length > limit ? all.slice(0, limit) : all;
  return { visible, hidden: all.length - visible.length, showMore: () => setLimit((n) => n + step * 4) };
}

/** Última fila de la tabla: abre las que faltan. No se pinta si no falta ninguna. */
export function MoreRows({ hidden, colSpan, onMore }: { hidden: number; colSpan: number; onMore: () => void }) {
  if (hidden <= 0) return null;
  return (
    <Table.Row>
      <Table.Cell colSpan={colSpan} textAlign="center" className="tt-rt-title">
        <Button type="button" basic size="small" onClick={onMore}>
          Ver {hidden === 1 ? 'la fila que falta' : `más filas (faltan ${hidden})`}
        </Button>
      </Table.Cell>
    </Table.Row>
  );
}
