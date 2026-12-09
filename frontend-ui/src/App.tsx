import { Navigate, Route, Routes } from 'react-router-dom';
import { Dimmer, Icon, Loader } from 'semantic-ui-react';
import type { ReactElement } from 'react';
import { useAuth } from './auth/AuthContext';
import type { Module } from './api/types';
import { homeFor } from './lib/format';
import Layout from './components/Layout';
import Login from './pages/Login';
import ChangePassword from './pages/ChangePassword';
import Formulario from './pages/Formulario';
import Gestion from './pages/Gestion';
import Busqueda from './pages/Busqueda';
import Informes from './pages/Informes';
import Usuarios from './pages/Usuarios';
import Catalogos from './pages/Catalogos';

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

  // El menú y las rutas salen de los módulos que la matriz de permisos le da al
  // rol. El backend aplica los mismos permisos en cada petición.
  const home = homeFor(user);
  const guard = (module: Module, el: ReactElement) =>
    user.modules.includes(module) ? el : <Navigate to={home} replace />;

  return (
    <Layout>
      <Routes>
        <Route path="/formulario" element={guard('FORMULARIO', <Formulario />)} />
        <Route path="/gestion" element={guard('GESTION', <Gestion />)} />
        <Route path="/busqueda" element={guard('BUSQUEDA', <Busqueda />)} />
        <Route path="/informes" element={guard('INFORMES', <Informes />)} />
        <Route path="/usuarios" element={guard('USUARIOS', <Usuarios />)} />
        <Route path="/catalogos" element={guard('CATALOGOS', <Catalogos />)} />
        <Route path="/cambiar-clave" element={<ChangePassword />} />
        <Route path="/sin-modulos" element={user.modules.length === 0 ? <SinModulos /> : <Navigate to={home} replace />} />
        <Route path="*" element={<Navigate to={home} replace />} />
      </Routes>
    </Layout>
  );
}

/** Un rol al que el Administrador le quitó todos los módulos. */
function SinModulos() {
  return (
    <div className="tt-page">
      <div className="tt-empty">
        <Icon name="lock" size="big" />
        <p>Tu rol no tiene módulos habilitados en este momento. Comunícate con el administrador.</p>
      </div>
    </div>
  );
}
