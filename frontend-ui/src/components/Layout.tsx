import type { ReactNode } from 'react';
import { NavLink, useNavigate } from 'react-router-dom';
import { Container, Dropdown, Icon, Menu, type SemanticICONS } from 'semantic-ui-react';
import { useAuth, useUser } from '../auth/AuthContext';
import type { Role } from '../api/types';
import { APP_NAME } from '../branding';
import { FORMULARIO_ROLES, GESTION_ROLES, ROLE_LABEL, SUPERVISION_ROLES } from '../lib/format';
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
  { to: '/catalogos', label: 'Catálogos', icon: 'list alternate outline', roles: SUPERVISION_ROLES },
];

export default function Layout({ children }: { children: ReactNode }) {
  const user = useUser();
  const { logout } = useAuth();
  const navigate = useNavigate();

  return (
    <div className="tt-app">
      <Menu fixed="top" borderless className="tt-topbar">
        <Container fluid className="tt-topbar-inner">
          <Menu.Item header className="tt-brand" as={NavLink} to="/">
            <Logo height={30} inverted />
            <span className="tt-brand-name">{APP_NAME}</span>
          </Menu.Item>
          {NAV.filter((n) => n.roles.includes(user.role)).map((n) => (
            <Menu.Item key={n.to} as={NavLink} to={n.to} className="tt-nav-item">
              <Icon name={n.icon} />
              {n.label}
            </Menu.Item>
          ))}
          <Menu.Menu position="right">
            <Dropdown
              item
              className="tt-user-menu"
              trigger={
                <span>
                  <Icon name="user circle" />
                  <span className="tt-user-name">{user.full_name}</span>
                  <span className="tt-user-role">{ROLE_LABEL[user.role]}{user.tienda ? ` · ${user.tienda}` : ''}</span>
                </span>
              }
            >
              <Dropdown.Menu>
                <Dropdown.Header content={`Usuario: ${user.username}`} />
                <Dropdown.Item icon="key" text="Cambiar contraseña" onClick={() => navigate('/cambiar-clave')} />
                <Dropdown.Divider />
                <Dropdown.Item icon="sign-out" text="Cerrar sesión" onClick={() => void logout()} />
              </Dropdown.Menu>
            </Dropdown>
          </Menu.Menu>
        </Container>
      </Menu>
      <main className="tt-main">{children}</main>
    </div>
  );
}
