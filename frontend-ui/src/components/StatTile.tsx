import type { ReactNode } from 'react';
import { Icon, type SemanticICONS } from 'semantic-ui-react';

export type Tone = 'blue' | 'cyan' | 'amber' | 'green' | 'plain';

interface Props {
  label: string;
  value: ReactNode;
  icon: SemanticICONS;
  /** Color de la paleta según el significado: ámbar pendiente, cian en curso, verde cerrado. */
  tone?: Tone;
  /** Para valores de texto (duraciones), que necesitan un tamaño menor que un número. */
  text?: boolean;
}

/** Indicador con número grande. Se acomoda en dos columnas en celular. */
export function StatTile({ label, value, icon, tone = 'plain', text }: Props) {
  return (
    <div className={`tt-tile tt-tile-${tone}`}>
      <span className="tt-tile-icon" aria-hidden="true">
        <Icon name={icon} />
      </span>
      <div className={`tt-tile-value${text ? ' tt-tile-value-text' : ''}`}>{value}</div>
      <div className="tt-tile-label">{label}</div>
    </div>
  );
}

export function StatTiles({ children, title }: { children: ReactNode; title?: string }) {
  return (
    <section className="tt-tiles-block">
      {title && <h2 className="tt-tiles-title">{title}</h2>}
      <div className="tt-tiles">{children}</div>
    </section>
  );
}
