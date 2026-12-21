import { Navigate, Route, Routes, useLocation } from 'react-router-dom';
import { Dimmer, Icon, Loader } from 'semantic-ui-react';
import { Suspense, lazy, useEffect, type ComponentType, type ReactElement } from 'react';
import { useAuth } from './auth/AuthContext';
import type { Module } from './api/types';
import { homeFor } from './lib/format';
import Layout from './components/Layout';
import Login from './pages/Login';
import ChangePassword from './pages/ChangePassword';
import { RESET_PATH, RestablecerClave } from './pages/RecuperarClave';
import Formulario from './pages/Formulario';
import Gestion from './pages/Gestion';
import Busqueda from './pages/Busqueda';
import { legalDocFor } from './legal/config';

// Las pantallas de los asesores (Formulario, Gestión y Búsqueda) van en el
// paquete principal: son el trabajo de todos los días y abren sin pedir nada
// más. Las de supervisión se descargan aparte, así quien abre el ingreso o
// trabaja como asesor no baja el código de Informes, Usuarios ni Catálogos.
type PageLoader = () => Promise<{ default: ComponentType }>;
const pages = {
  INFORMES: () => import('./pages/Informes'),
  USUARIOS: () => import('./pages/Usuarios'),
  CATALOGOS: () => import('./pages/Catalogos'),
} satisfies Partial<Record<Module, PageLoader>>;
const Informes = lazy(pages.INFORMES);
const Usuarios = lazy(pages.USUARIOS);
const Catalogos = lazy(pages.CATALOGOS);
// Las páginas legales (datos personales, cookies y condiciones de uso) son
// públicas y casi nadie las abre: tampoco van en el paquete principal.
const Legal = lazy(() => import('./pages/Legal'));

/** Baja el código de un módulo antes de que se abra. Los del paquete principal no piden nada. */
function preload(module: Module | undefined) {
  const load = module ? (pages as Partial<Record<Module, PageLoader>>)[module] : undefined;
  if (load) void load().catch(() => undefined);
}

// Quien entra por la dirección de una pantalla (o recarga la pestaña) baja el
// código de esa pantalla mientras se renueva la sesión, no después.
const byPath: Record<string, Module> = {
  '/informes': 'INFORMES',
  '/usuarios': 'USUARIOS',
  '/catalogos': 'CATALOGOS',
};
// En el ingreso se adelanta la pantalla de inicio de quien usó este navegador
// la última vez. Solo se guarda la ruta ("/informes"), ningún dato del usuario.
const HOME_KEY = 'tt:inicio';
function lastHome(): string {
  try {
    return window.localStorage.getItem(HOME_KEY) ?? '';
  } catch {
    return '';
  }
}
preload(byPath[window.location.pathname] ?? byPath[lastHome()]);

const cargando = (
  <Dimmer active inverted page>
    <Loader size="large">Cargando…</Loader>
  </Dimmer>
);

export default function App() {
  const { status, user } = useAuth();
  const { pathname } = useLocation();

  // En cuanto hay sesión se bajan, en segundo plano, los módulos del rol:
  // cuando el usuario cambia de pantalla ya están en el navegador.
  const modules = user?.modules.join(',') ?? '';
  const homePath = user ? homeFor(user) : '';
  useEffect(() => {
    if (!modules) return;
    try {
      window.localStorage.setItem(HOME_KEY, homePath);
    } catch {
      // Navegación privada o almacenamiento bloqueado: solo se pierde el adelanto.
    }
    const timer = window.setTimeout(() => {
      for (const m of modules.split(',') as Module[]) preload(m);
    }, 300);
    return () => window.clearTimeout(timer);
  }, [modules, homePath]);

  // El enlace del correo para crear la contraseña se atiende sin sesión, y
  // también si en este navegador quedó una abierta: al cambiarla se cierran todas.
  if (window.location.pathname === RESET_PATH) return <RestablecerClave />;
  // Las páginas legales se leen con sesión o sin ella, sin esperar a saber si la hay.
  const legal = legalDocFor(pathname);
  if (legal) {
    return (
      <Suspense fallback={cargando}>
        <Legal doc={legal} />
      </Suspense>
    );
  }
  if (status === 'loading') return cargando;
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
      <Suspense fallback={cargando}>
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
      </Suspense>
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
