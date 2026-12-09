import type { ReactNode } from 'react';
import { NavLink, useNavigate } from 'react-router-dom';
import { Container, Dropdown, Icon, Menu, type SemanticICONS } from 'semantic-ui-react';
import { useAuth, useUser } from '../auth/AuthContext';
import type { Role } from '../api/types';
import { APP_NAME } from '../branding';
import { CATALOGOS_ROLES, FORMULARIO_ROLES, GESTION_ROLES, ROLE_LABEL, SUPERVISION_ROLES } from '../lib/format';
import Logo from './Logo';

interface NavItem {
  to: string;
  label: string;
  icon: SemanticICONS;
  roles: Role[];
}

const NAV: NavItem[] = [
  { to: '/formulario', label: 'Formulario', icon: 'edit outline', roles: FORMULARIO_ROLES },
  { to: '/gestion', label: 'Gestión', icon: 'headphones', roles: GESTION_ROLES },
  { to: '/informes', label: 'Informes', icon: 'chart bar outline', roles: SUPERVISION_ROLES },
  {
    to: '/busqueda',
    label: 'Búsqueda',
    icon: 'search',
    roles: ['ADMINISTRADOR', 'COORDINADOR', 'SUPERVISOR_CALL', 'SUPERVISOR_TIENDA', 'ASESOR_CALL', 'ASESOR_TIENDA'],
  },
  { to: '/usuarios', label: 'Usuarios', icon: 'users', roles: SUPERVISION_ROLES },
  { to: '/catalogos', label: 'Catálogos', icon: 'list alternate outline', roles: CATALOGOS_ROLES },
];

export default function Layout({ children }: { children: ReactNode }) {
  const user = useUser();
  const { logout } = useAuth();
  const navigate = useNavigate();
  const nav = NAV.filter((n) => n.roles.includes(user.role));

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
                    <span className="tt-user-role">{ROLE_LABEL[user.role]}{user.tienda ? ` · ${user.tienda}` : ''}</span>
                  </span>
                </span>
              }
            >
              <Dropdown.Menu>
                <Dropdown.Header content={user.full_name} />
                <Dropdown.Header className="tt-user-menu-role" content={`${ROLE_LABEL[user.role]}${user.tienda ? ` · ${user.tienda}` : ''} · ${user.username}`} />
                <Dropdown.Divider />
                <Dropdown.Item icon="key" text="Cambiar contraseña" onClick={() => navigate('/cambiar-clave')} />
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
