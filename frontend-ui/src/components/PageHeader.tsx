import type { ReactNode } from 'react';
import { Icon, type SemanticICONS } from 'semantic-ui-react';

interface Props {
  icon: SemanticICONS;
  title: string;
  subtitle?: ReactNode;
  /** Acciones de la página (botones, filtros). En celular bajan debajo del título. */
  children?: ReactNode;
}

/** Encabezado de página con la identidad de marca. */
export default function PageHeader({ icon, title, subtitle, children }: Props) {
  return (
    <header className="tt-hero">
      <div className="tt-hero-main">
        <span className="tt-hero-icon" aria-hidden="true">
          <Icon name={icon} />
        </span>
        <div className="tt-hero-text">
          <h1 className="tt-hero-title">{title}</h1>
          {subtitle && <p className="tt-hero-sub">{subtitle}</p>}
        </div>
      </div>
      {children && <div className="tt-hero-tools">{children}</div>}
    </header>
  );
}
