import type { ReactNode } from 'react';
import { APP_NAME } from '../branding';
import Logo from './Logo';

interface Props {
  title: string;
  subtitle: ReactNode;
  children: ReactNode;
  foot?: ReactNode;
}

/** Pantallas sin sesión (ingreso y cambio obligatorio de contraseña). */
export default function AuthShell({ title, subtitle, children, foot }: Props) {
  return (
    <div className="tt-login">
      <div className="tt-login-brand">
        <div className="tt-login-brand-inner">
          <Logo height={68} inverted />
          <p className="tt-login-brand-name">{APP_NAME}</p>
          <p className="tt-login-brand-sub">Plataforma operativa interna</p>
        </div>
        <span className="tt-login-shape tt-login-shape-a" aria-hidden="true" />
        <span className="tt-login-shape tt-login-shape-b" aria-hidden="true" />
        <span className="tt-login-shape tt-login-shape-c" aria-hidden="true" />
      </div>
      <div className="tt-login-panel">
        <div className="tt-login-box">
          <h1 className="tt-login-title">{title}</h1>
          <p className="tt-login-subtitle">{subtitle}</p>
          <div className="tt-login-card">{children}</div>
          {foot && <p className="tt-login-foot">{foot}</p>}
        </div>
      </div>
    </div>
  );
}
