import { Navigate, Route, Routes } from 'react-router-dom';
import { Dimmer, Loader } from 'semantic-ui-react';
import type { ReactElement } from 'react';
import { useAuth } from './auth/AuthContext';
import type { Role } from './api/types';
import { FORMULARIO_ROLES, GESTION_ROLES, homeFor, SUPERVISION_ROLES } from './lib/format';
import Layout from './components/Layout';
import Login from './pages/Login';
import ChangePassword from './pages/ChangePassword';
import RegistrarCedula from './pages/RegistrarCedula';
import Formulario from './pages/Formulario';
import Gestion from './pages/Gestion';
import Busqueda from './pages/Busqueda';
import Informes from './pages/Informes';
import Usuarios from './pages/Usuarios';
import Catalogos from './pages/Catalogos';

const ALL: Role[] = ['ADMINISTRADOR', 'COORDINADOR', 'SUPERVISOR_CALL', 'SUPERVISOR_TIENDA', 'ASESOR_CALL', 'ASESOR_TIENDA'];

export default function App() {
  const { status, user } = useAuth();

  if (status === 'loading') {
    return (
      <Dimmer active inverted page>
        <Loader size="large">Cargando…</Loader>
      </Dimmer>
    );
  }
  if (status === 'anonymous' || !user) return <Login />;
  // Primer ingreso o contraseña restablecida: no se muestra ningún módulo.
  if (user.must_change_password) return <ChangePassword forced />;
  // Usuario creado antes del ingreso con cédula: la registra una sola vez.
  if (user.must_set_cedula) return <RegistrarCedula />;

  // El menú y las rutas se limitan al rol. El backend aplica los mismos permisos.
  const guard = (roles: Role[], el: ReactElement) =>
    roles.includes(user.role) ? el : <Navigate to={homeFor(user.role)} replace />;

  return (
    <Layout>
      <Routes>
        <Route path="/formulario" element={guard(FORMULARIO_ROLES, <Formulario />)} />
        <Route path="/gestion" element={guard(GESTION_ROLES, <Gestion />)} />
        <Route path="/busqueda" element={guard(ALL, <Busqueda />)} />
        <Route path="/informes" element={guard(SUPERVISION_ROLES, <Informes />)} />
        <Route path="/usuarios" element={guard(SUPERVISION_ROLES, <Usuarios />)} />
        <Route path="/catalogos" element={guard(SUPERVISION_ROLES, <Catalogos />)} />
        <Route path="/cambiar-clave" element={<ChangePassword />} />
        <Route path="*" element={<Navigate to={homeFor(user.role)} replace />} />
      </Routes>
    </Layout>
  );
}
