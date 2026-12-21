import type { ReactNode } from 'react';
import { NavLink, useNavigate } from 'react-router-dom';
import { Container, Dropdown, Icon, Menu, type SemanticICONS } from 'semantic-ui-react';
import { useAuth, useUser } from '../auth/AuthContext';
import type { Module } from '../api/types';
import { APP_NAME } from '../branding';
import { LEGAL_PATHS } from '../legal/config';
import { MODULE_LABEL, MODULE_PATH, ROLE_LABEL, entidadLabel, usesEntidad } from '../lib/format';
import Logo from './Logo';

// Orden del menú. Cada módulo aparece si la matriz de permisos se lo da al rol.
const NAV: { module: Module; icon: SemanticICONS }[] = [
  { module: 'FORMULARIO', icon: 'edit outline' },
  { module: 'GESTION', icon: 'headphones' },
  { module: 'INFORMES', icon: 'chart bar outline' },
  { module: 'BUSQUEDA', icon: 'search' },
  { module: 'USUARIOS', icon: 'users' },
  { module: 'CATALOGOS', icon: 'list alternate outline' },
];

export default function Layout({ children }: { children: ReactNode }) {
  const user = useUser();
  const { logout } = useAuth();
  const navigate = useNavigate();
  const nav = NAV.filter((n) => user.modules.includes(n.module)).map((n) => ({
    to: MODULE_PATH[n.module],
    label: MODULE_LABEL[n.module],
    icon: n.icon,
  }));
  // Los roles de Call Center ven en su menú su entidad (ABAI, Emtelco, Tigo) y
  // la operación a la que están limitados.
  const scope = [
    ROLE_LABEL[user.role],
    user.tienda,
    usesEntidad(user.role) ? (user.entidad_call ?? 'Sin entidad asignada') : null,
    !usesEntidad(user.role)
      ? null
      : user.entidad || user.mixto_enabled
        ? `Operación ${entidadLabel(user.entidad, user.mixto_enabled)}`
        : 'Sin operación asignada',
  ]
    .filter(Boolean)
    .join(' · ');

  return (
    <div className="tt-app">
      <Menu fixed="top" borderless className="tt-topbar">
        <Container fluid className="tt-topbar-inner">
          <Menu.Item header className="tt-brand" as={NavLink} to="/">
            <Logo height={30} inverted />
            <span className="tt-brand-name">{APP_NAME}</span>
          </Menu.Item>
          {nav.map((n) => (
            <Menu.Item key={n.to} as={NavLink} to={n.to} className="tt-nav-item">
              <Icon name={n.icon} />
              {n.label}
            </Menu.Item>
          ))}
          <Menu.Menu position="right">
            <Dropdown
              item
              className="tt-user-menu"
              aria-label="Menú de usuario"
              trigger={
                <span className="tt-user-trigger">
                  <span className="tt-user-avatar" aria-hidden="true">{initials(user.full_name)}</span>
                  <span className="tt-user-text">
                    <span className="tt-user-name">{user.full_name}</span>
                    <span className="tt-user-role">{scope}</span>
                  </span>
                </span>
              }
            >
              <Dropdown.Menu>
                <Dropdown.Header content={user.full_name} />
                <Dropdown.Header className="tt-user-menu-role" content={`${scope} · ${user.username}`} />
                <Dropdown.Divider />
                <Dropdown.Item icon="key" text="Cambiar contraseña" onClick={() => navigate('/cambiar-clave')} />
                <Dropdown.Item icon="shield alternate" text="Datos personales y cookies" onClick={() => navigate(LEGAL_PATHS.privacidad)} />
                <Dropdown.Item icon="file alternate outline" text="Condiciones de uso" onClick={() => navigate(LEGAL_PATHS.terminos)} />
                <Dropdown.Item icon="sign-out" text="Cerrar sesión" onClick={() => void logout()} />
              </Dropdown.Menu>
            </Dropdown>
          </Menu.Menu>
        </Container>
      </Menu>
      <main className="tt-main">{children}</main>
      {/* En celular la navegación va abajo, al alcance del pulgar. */}
      <nav className="tt-bottomnav" aria-label="Módulos">
        {nav.map((n) => (
          <NavLink key={n.to} to={n.to} className="tt-bottomnav-item">
            <Icon name={n.icon} />
            <span>{n.label}</span>
          </NavLink>
        ))}
      </nav>
    </div>
  );
}

function initials(name: string): string {
  const parts = name.trim().split(/\s+/).filter(Boolean);
  const first = parts[0]?.[0] ?? '';
  const last = parts.length > 1 ? parts[parts.length - 1][0] : '';
  return (first + last).toUpperCase() || '?';
}
