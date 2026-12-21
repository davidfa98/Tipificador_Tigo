import { useCallback, useEffect, useRef, useState, type FormEvent } from 'react';
import { Button, Confirm, Dropdown, Form, Icon, Input, Label, Message, Modal, Pagination, Segment, Table } from 'semantic-ui-react';
import { ApiError, errorMessage, get, patch, post } from '../api/client';
import type { Role, UserView, UsersPage } from '../api/types';
import { useUser } from '../auth/AuthContext';
import PageHeader from '../components/PageHeader';
import { ROLE_LABEL, entidadLabel, formatDateTime, managesMfa, usesEntidad } from '../lib/format';
import CargarCorreos from './CargarCorreos';
import MesaAyudaBandeja from './MesaAyudaBandeja';
import RolesPermisos from './RolesPermisos';
import VerificacionDosPasos from './VerificacionDosPasos';
import { useCatalogs } from '../lib/useCatalogs';
import { normalizeCedula, normalizeEmail, validCedula, validEmail } from '../lib/validation';

const CEDULA_RULE = 'Escribe la cédula solo con números, entre 5 y 12 dígitos.';
const EMAIL_RULE = 'Escribe un correo válido, por ejemplo nombre@correo.com.';

const NEEDS_TIENDA: Role[] = ['ASESOR_TIENDA', 'SUPERVISOR_TIENDA'];

type EstadoFiltro = '' | 'activos' | 'inactivos';

/** Lo que se le pide al servidor: texto buscado, filtros y página. */
interface Filters {
  q: string;
  role: Role | '';
  estado: EstadoFiltro;
  /** '' todas, 'mixto' los de Call Center sin operación, o el id de la operación. */
  entidad: string;
  /** '' todas, o el id de la entidad de Call Center (ABAI, Emtelco, Tigo). */
  entidadCall: string;
  page: number;
}

const NO_FILTERS: Filters = { q: '', role: '', estado: '', entidad: '', entidadCall: '', page: 1 };

// Valor del selector para un usuario de Call Center sin operación. Es Mixto
// (atiende todas) cuando está activado; si no, está pendiente de asignar.
const MIXTO = 'mixto';

// Semantic UI no muestra el texto de una opción con valor vacío: "todos" tiene valor propio.
const ALL = 'TODOS';

const ESTADO_OPTIONS = [
  { key: ALL, value: ALL, text: 'Todos los estados' },
  { key: 'activos', value: 'activos', text: 'Activos' },
  { key: 'inactivos', value: 'inactivos', text: 'Inactivos' },
];

// Espera tras la última tecla antes de buscar solo.
const SEARCH_DELAY_MS = 350;

interface Credentials {
  username: string;
  password: string;
  title: string;
}

export default function Usuarios() {
  const me = useUser();
  const { catalogs } = useCatalogs();
  const roles = me.creatable_roles;
  // "Roles y permisos" es exclusivo del Administrador. La verificación en dos
  // pasos la administran el Administrador y el Líder.
  const isAdmin = me.role === 'ADMINISTRADOR';
  const canMfa = managesMfa(me.role);
  const [tab, setTab] = useState<'usuarios' | 'mesa' | 'permisos' | 'verificacion'>('usuarios');
  // Administran a todos los usuarios el Administrador, el Líder y el Back de
  // Accesos. El Supervisor Call solo a los asesores de su entidad y operación.
  const managesAll = me.role === 'ADMINISTRADOR' || me.role === 'LIDER' || me.role === 'BACK';
  // La bandeja de la mesa de ayuda la tienen quienes administran a todos.
  const tabs = [
    { key: 'usuarios' as const, label: 'Usuarios', show: true },
    { key: 'mesa' as const, label: 'Mesa de ayuda', show: managesAll },
    { key: 'permisos' as const, label: 'Roles y permisos', show: isAdmin },
    { key: 'verificacion' as const, label: 'Verificación en dos pasos', show: canMfa },
  ].filter((t) => t.show);
  // El servidor exige el alcance de cada quien en cada petición.
  const managesCall = roles.some(usesEntidad);
  // Operaciones del catálogo. Mixto solo si está activado.
  const operaciones = (catalogs?.OPERACION ?? []).map((o) => ({ key: String(o.id), value: String(o.id), text: o.label }));
  const entidadOptions = me.mixto_enabled
    ? [{ key: MIXTO, value: MIXTO, text: 'Mixto (todas las operaciones)' }, ...operaciones]
    : operaciones;
  // Entidades de Call Center del catálogo. El Asesor Call pertenece siempre a
  // un aliado: la entidad general es para quien supervisa a todas.
  const entidadesCall = catalogs?.ENTIDAD ?? [];
  const entidadCallOptions = (forRole: Role | '') =>
    entidadesCall
      .filter((e) => forRole !== 'ASESOR_CALL' || !e.alcance_general)
      .map((e) => ({ key: String(e.id), value: String(e.id), text: e.alcance_general ? `${e.label} (ve todas las entidades)` : e.label }));
  const regionalOptions = (catalogs?.REGIONAL ?? []).map((r) => ({ key: r.id, value: r.id, text: r.label }));
  // El servidor busca, filtra y pagina: la pantalla solo guarda la página visible.
  const [data, setData] = useState<UsersPage | null>(null);
  const [filters, setFilters] = useState<Filters>(NO_FILTERS);
  const [search, setSearch] = useState('');
  const [loading, setLoading] = useState(false);
  const requestSeq = useRef(0);
  const [error, setError] = useState<string | null>(null);
  const [busyId, setBusyId] = useState<number | null>(null);

  const [open, setOpen] = useState(false);
  const [username, setUsername] = useState('');
  const [fullName, setFullName] = useState('');
  const [email, setEmail] = useState('');
  const [role, setRole] = useState<Role | ''>(roles.length === 1 ? roles[0] : '');
  const [regionalId, setRegionalId] = useState<number | null>(null);
  const [tiendaId, setTiendaId] = useState<number | null>(null);
  // '' es sin elegir todavía.
  const [entidad, setEntidad] = useState<string>('');
  const [entidadCall, setEntidadCall] = useState<string>('');
  const [fields, setFields] = useState<Record<string, string>>({});
  const [formError, setFormError] = useState<string | null>(null);
  const [saving, setSaving] = useState(false);

  const [credentials, setCredentials] = useState<Credentials | null>(null);
  const [copied, setCopied] = useState(false);
  const [confirmReset, setConfirmReset] = useState<UserView | null>(null);
  // Carga de correos en bloque: solo quien administra a todos.
  const [cargarCorreos, setCargarCorreos] = useState(false);

  // Edición de un usuario existente. El rol solo lo cambia el Administrador.
  const [editing, setEditing] = useState<UserView | null>(null);
  const [editName, setEditName] = useState('');
  const [editCedula, setEditCedula] = useState('');
  const [editEmail, setEditEmail] = useState('');
  const [editRole, setEditRole] = useState<Role | ''>('');
  const [editRegionalId, setEditRegionalId] = useState<number | null>(null);
  const [editTiendaId, setEditTiendaId] = useState<number | null>(null);
  const [editEntidad, setEditEntidad] = useState<string>('');
  const [editEntidadCall, setEditEntidadCall] = useState<string>('');
  const [editFields, setEditFields] = useState<Record<string, string>>({});
  const [editError, setEditError] = useState<string | null>(null);

  const needsTienda = role !== '' && NEEDS_TIENDA.includes(role);
  const needsEntidad = role !== '' && usesEntidad(role);
  // Las tiendas de la regional elegida.
  const tiendaOptions = (catalogs?.TIENDA ?? [])
    .filter((t) => regionalId != null && t.parent_id === regionalId)
    .map((t) => ({ key: t.id, value: t.id, text: t.label }));
  // Si la regional tiene una sola tienda, queda seleccionada.
  const tiendaElegida = tiendaId ?? (tiendaOptions.length === 1 ? tiendaOptions[0].value : null);
  const pickRegional = (regional: number | null) => {
    setRegionalId(regional);
    setTiendaId(null);
  };

  // Al cambiar el rol se piden los datos que el rol nuevo necesita: la tienda
  // en los de tienda, la entidad y la operación en los de Call Center.
  const editRoleChanged = editing != null && editRole !== '' && editRole !== editing.role;
  const editUsesEntidad = editing != null && usesEntidad(editRole || editing.role);
  const editNeedsTienda = editRoleChanged && NEEDS_TIENDA.includes(editRole);
  const editTiendaOptions = (catalogs?.TIENDA ?? [])
    .filter((t) => editRegionalId != null && t.parent_id === editRegionalId)
    .map((t) => ({ key: t.id, value: t.id, text: t.label }));
  const editTiendaElegida = editTiendaId ?? (editTiendaOptions.length === 1 ? editTiendaOptions[0].value : null);
  const pickEditRole = (next: Role) => {
    setEditRole(next);
    // Un Asesor Call no puede quedar en la entidad general.
    if (next === 'ASESOR_CALL' && entidadesCall.some((e) => String(e.id) === editEntidadCall && e.alcance_general)) {
      setEditEntidadCall('');
    }
  };

  const load = useCallback(() => {
    const seq = ++requestSeq.current;
    const params = new URLSearchParams({ page: String(filters.page) });
    if (filters.q) params.set('q', filters.q);
    if (filters.role) params.set('role', filters.role);
    if (filters.estado) params.set('estado', filters.estado);
    if (filters.entidad) params.set('entidad', filters.entidad);
    if (filters.entidadCall) params.set('entidad_call', filters.entidadCall);
    setLoading(true);
    get<UsersPage>(`/api/users?${params}`)
      .then((r) => {
        if (seq !== requestSeq.current) return; // llegó tarde: ya se pidió otra cosa
        const lastPage = Math.max(1, Math.ceil(r.total / r.page_size));
        if (r.page > lastPage) {
          // La página quedó vacía (por ejemplo, al desactivar al último de la lista).
          setFilters((f) => ({ ...f, page: lastPage }));
          return;
        }
        setData(r);
        setError(null);
        setLoading(false);
      })
      .catch((e) => {
        if (seq !== requestSeq.current) return;
        setError(errorMessage(e));
        setLoading(false);
      });
  }, [filters]);
  useEffect(load, [load]);

  // Busca solo poco después de dejar de escribir; el botón y Enter buscan de inmediato.
  const applySearch = useCallback((text: string) => {
    const q = text.trim();
    setFilters((f) => (f.q === q ? f : { ...f, q, page: 1 }));
  }, []);
  useEffect(() => {
    const timer = window.setTimeout(() => applySearch(search), SEARCH_DELAY_MS);
    return () => window.clearTimeout(timer);
  }, [search, applySearch]);

  const clearFilters = () => {
    setSearch('');
    setFilters(NO_FILTERS);
  };
  const filtered =
    filters.q !== '' || filters.role !== '' || filters.estado !== '' || filters.entidad !== '' || filters.entidadCall !== '';
  const users = data?.users ?? null;
  const total = data?.total ?? 0;
  const pageSize = data?.page_size ?? 20;
  const totalPages = Math.max(1, Math.ceil(total / pageSize));
  const firstShown = total === 0 ? 0 : (filters.page - 1) * pageSize + 1;
  const lastShown = Math.min(total, firstShown + (users?.length ?? 0) - 1);

  const openCreate = () => {
    setUsername('');
    setFullName('');
    setEmail('');
    setRole(roles.length === 1 ? roles[0] : '');
    pickRegional(null);
    // Quien solo administra su entidad y su operación crea en ellas.
    setEntidad(!managesAll && me.entidad_id != null ? String(me.entidad_id) : '');
    setEntidadCall(!managesAll && me.entidad_call_id != null ? String(me.entidad_call_id) : '');
    setFields({});
    setFormError(null);
    setOpen(true);
  };

  const create = async (e: FormEvent) => {
    e.preventDefault();
    if (saving) return;
    setSaving(true);
    setFields({});
    setFormError(null);
    try {
      const res = await post<{ user: UserView; temporary_password: string }>('/api/users', {
        username,
        full_name: fullName,
        email: normalizeEmail(email),
        role,
        tienda_id: needsTienda ? tiendaElegida : null,
        regional_id: needsTienda ? regionalId : null,
        // La operación y la entidad solo aplican a los roles de Call Center.
        entidad_id: needsEntidad && entidad !== MIXTO && entidad !== '' ? Number(entidad) : null,
        entidad_call_id: needsEntidad && entidadCall !== '' ? Number(entidadCall) : null,
      });
      setOpen(false);
      setCopied(false);
      setCredentials({ username: res.user.username, password: res.temporary_password, title: 'Usuario creado' });
      load();
    } catch (err) {
      if (err instanceof ApiError && Object.keys(err.fields).length > 0) setFields(err.fields);
      else setFormError(errorMessage(err));
    } finally {
      setSaving(false);
    }
  };

  const openEdit = (u: UserView) => {
    setEditing(u);
    setEditName(u.full_name);
    setEditCedula(normalizeCedula(u.username));
    setEditEmail(u.email ?? '');
    setEditRole(u.role);
    setEditRegionalId(u.regional_id);
    setEditTiendaId(u.tienda_id);
    setEditEntidad(u.entidad_id != null ? String(u.entidad_id) : me.mixto_enabled ? MIXTO : '');
    setEditEntidadCall(u.entidad_call_id != null ? String(u.entidad_call_id) : '');
    setEditFields({});
    setEditError(null);
  };

  const saveEdit = async (e: FormEvent) => {
    e.preventDefault();
    if (saving || !editing) return;
    setSaving(true);
    setEditFields({});
    setEditError(null);
    try {
      // La operación y la entidad solo se envían para los roles de Call Center,
      // y solo si hay una elegida: a quien sigue sin ellas se le puede corregir
      // otro dato sin asignárselas.
      const body: Record<string, unknown> = { full_name: editName, username: editCedula, email: normalizeEmail(editEmail) };
      if (editRoleChanged) body.role = editRole;
      if (editUsesEntidad) {
        if (editEntidad !== '') body.entidad_id = editEntidad === MIXTO ? null : Number(editEntidad);
        if (editEntidadCall !== '') body.entidad_call_id = Number(editEntidadCall);
      }
      if (editNeedsTienda) {
        body.tienda_id = editTiendaElegida;
        body.regional_id = editRegionalId;
      }
      await patch(`/api/users/${editing.id}`, body);
      setEditing(null);
      load();
    } catch (err) {
      if (err instanceof ApiError && Object.keys(err.fields).length > 0) setEditFields(err.fields);
      else setEditError(errorMessage(err));
    } finally {
      setSaving(false);
    }
  };

  const toggleActive = async (u: UserView) => {
    setBusyId(u.id);
    try {
      await patch(`/api/users/${u.id}`, { is_active: !u.is_active });
      load();
    } catch (e) {
      setError(errorMessage(e));
    } finally {
      setBusyId(null);
    }
  };

  const resetPassword = async (u: UserView) => {
    setConfirmReset(null);
    setBusyId(u.id);
    try {
      const res = await post<{ username: string; temporary_password: string }>(`/api/users/${u.id}/reset-password`);
      setCopied(false);
      setCredentials({ username: res.username, password: res.temporary_password, title: 'Contraseña restablecida' });
      load();
    } catch (e) {
      setError(errorMessage(e));
    } finally {
      setBusyId(null);
    }
  };

  const copy = async () => {
    if (!credentials) return;
    try {
      await navigator.clipboard.writeText(credentials.password);
      setCopied(true);
    } catch {
      setCopied(false);
    }
  };

  return (
    <div className="tt-page">
      <PageHeader
        icon="users"
        title="Usuarios"
        subtitle={
          managesAll
            ? `Puedes crear y administrar: ${roles.map((r) => ROLE_LABEL[r]).join(', ')}.`
            : `Puedes crear y consultar: ${roles.map((r) => ROLE_LABEL[r]).join(', ')} de ${me.entidad_call ?? 'tu entidad'}${me.entidad ? `, operación ${me.entidad}` : ''}. Los cambios y las contraseñas los atiende la mesa de ayuda.`
        }
      >
        {tabs.length > 1 && (
          <div className="tt-segmented" role="tablist" aria-label="Secciones de Usuarios">
            {tabs.map((t) => (
              <button
                key={t.key}
                type="button"
                role="tab"
                aria-selected={tab === t.key}
                className={`tt-segmented-item${tab === t.key ? ' active' : ''}`}
                onClick={() => setTab(t.key)}
              >
                {t.label}
              </button>
            ))}
          </div>
        )}
        {tab === 'usuarios' && managesAll && (
          <Button className="tt-hero-button" onClick={() => setCargarCorreos(true)}>
            <Icon name="mail" />
            Cargar correos
          </Button>
        )}
        {tab === 'usuarios' && (
          <Button className="tt-hero-button" onClick={openCreate}>
            <Icon name="user plus" />
            Nuevo usuario
          </Button>
        )}
      </PageHeader>
      {managesAll && <CargarCorreos open={cargarCorreos} onClose={() => setCargarCorreos(false)} onDone={load} />}

      {tab === 'mesa' && <MesaAyudaBandeja />}
      {isAdmin && tab === 'permisos' && <RolesPermisos />}
      {canMfa && tab === 'verificacion' && <VerificacionDosPasos />}

      {tab === 'usuarios' && error && <Message negative content={error} onDismiss={() => setError(null)} />}

      {tab === 'usuarios' && (
      <Segment className="tt-card" loading={!data && !error}>
        <form
          className="tt-users-tools"
          role="search"
          onSubmit={(e) => {
            e.preventDefault();
            applySearch(search);
          }}
        >
          <Input
            id="tt-usuarios-buscar"
            className="tt-users-search"
            icon={
              search ? (
                <Icon name="close" link aria-label="Borrar la búsqueda" onClick={() => setSearch('')} />
              ) : (
                <Icon name="search" />
              )
            }
            loading={loading && !!data && !search}
            placeholder="Buscar por nombre o cédula"
            aria-label="Buscar usuarios por nombre o cédula"
            autoComplete="off"
            maxLength={80}
            value={search}
            onChange={(_, d) => setSearch(d.value)}
          />
          <Button primary type="submit" className="tt-users-search-btn" loading={loading && !!data}>
            <Icon name="search" />
            Buscar
          </Button>
          {roles.length > 1 && (
            <Dropdown
              id="tt-usuarios-filtro-rol"
              selection
              aria-label="Filtrar por rol"
              className="tt-users-filter"
              options={[{ key: ALL, value: ALL, text: 'Todos los roles' }, ...roles.map((r) => ({ key: r, value: r, text: ROLE_LABEL[r] }))]}
              value={filters.role || ALL}
              onChange={(_, d) => setFilters((f) => ({ ...f, role: d.value === ALL ? '' : (d.value as Role), page: 1 }))}
            />
          )}
          <Dropdown
            id="tt-usuarios-filtro-estado"
            selection
            aria-label="Filtrar por estado"
            className="tt-users-filter"
            options={ESTADO_OPTIONS}
            value={filters.estado || ALL}
            onChange={(_, d) => setFilters((f) => ({ ...f, estado: d.value === ALL ? '' : (d.value as EstadoFiltro), page: 1 }))}
          />
          {managesCall && managesAll && (
            <Dropdown
              id="tt-usuarios-filtro-entidad-call"
              selection
              aria-label="Filtrar por entidad"
              className="tt-users-filter"
              options={[
                { key: ALL, value: ALL, text: 'Todas las entidades' },
                ...entidadesCall.map((e) => ({ key: String(e.id), value: String(e.id), text: e.label })),
              ]}
              value={filters.entidadCall || ALL}
              onChange={(_, d) => setFilters((f) => ({ ...f, entidadCall: d.value === ALL ? '' : String(d.value), page: 1 }))}
            />
          )}
          {managesCall && managesAll && (
            <Dropdown
              id="tt-usuarios-filtro-entidad"
              selection
              aria-label="Filtrar por operación"
              className="tt-users-filter"
              options={[
                { key: ALL, value: ALL, text: 'Todas las operaciones' },
                ...operaciones,
                { key: MIXTO, value: MIXTO, text: entidadLabel(null, me.mixto_enabled) },
              ]}
              value={filters.entidad || ALL}
              onChange={(_, d) => setFilters((f) => ({ ...f, entidad: d.value === ALL ? '' : String(d.value), page: 1 }))}
            />
          )}
        </form>
        {data && (
          <p className="tt-users-count" role="status" aria-live="polite">
            {total === 0
              ? 'Sin resultados'
              : `Mostrando ${firstShown} a ${lastShown} de ${total} ${total === 1 ? 'usuario' : 'usuarios'}`}
            {filtered && total > 0 && (
              <>
                {' · '}
                <button type="button" className="tt-link" onClick={clearFilters}>
                  Quitar filtros
                </button>
              </>
            )}
          </p>
        )}

        {users && users.length === 0 ? (
          <div className="tt-empty">
            <Icon name={filtered ? 'search' : 'users'} size="big" />
            {filtered ? (
              <>
                <p>Ningún usuario coincide con la búsqueda.</p>
                <Button basic primary onClick={clearFilters}>
                  Quitar filtros
                </Button>
              </>
            ) : (
              <p>Aún no hay usuarios creados.</p>
            )}
          </div>
        ) : (
          <Table compact basic="very" unstackable className="tt-rtable">
            <Table.Header>
              <Table.Row>
                <Table.HeaderCell>Nombre</Table.HeaderCell>
                <Table.HeaderCell>Cédula</Table.HeaderCell>
                <Table.HeaderCell>Rol</Table.HeaderCell>
                <Table.HeaderCell>Tienda</Table.HeaderCell>
                <Table.HeaderCell>Entidad</Table.HeaderCell>
                <Table.HeaderCell>Estado</Table.HeaderCell>
                <Table.HeaderCell>Último ingreso</Table.HeaderCell>
                {managesAll && <Table.HeaderCell />}
              </Table.Row>
            </Table.Header>
            <Table.Body>
              {users?.map((u) => (
                <Table.Row key={u.id} disabled={busyId === u.id}>
                  <Table.Cell className="tt-rt-title">
                    {u.full_name}
                    <div className="tt-sub">{u.email ?? 'Sin correo registrado'}</div>
                  </Table.Cell>
                  <Table.Cell data-label="Cédula">{u.username}</Table.Cell>
                  <Table.Cell data-label="Rol">{ROLE_LABEL[u.role]}</Table.Cell>
                  <Table.Cell data-label="Tienda">
                    {u.tienda ?? '—'}
                    {u.regional && <div className="tt-sub">Regional {u.regional}</div>}
                  </Table.Cell>
                  <Table.Cell data-label="Entidad">
                    {usesEntidad(u.role) ? (
                      <>
                        {u.entidad_call ?? 'Sin entidad'}
                        <div className="tt-sub">Operación {entidadLabel(u.entidad, me.mixto_enabled)}</div>
                      </>
                    ) : (
                      '—'
                    )}
                  </Table.Cell>
                  <Table.Cell data-label="Estado" className="tt-rt-estado">
                    {u.is_active ? (
                      <Label size="small" className="tt-estado tt-estado-gestionado">Activo</Label>
                    ) : (
                      <Label size="small">Inactivo</Label>
                    )}
                    {u.locked && <Label size="small" className="tt-estado tt-estado-pendiente">Bloqueado</Label>}
                    {u.must_change_password && u.is_active && <div className="tt-sub">Debe cambiar la contraseña</div>}
                  </Table.Cell>
                  <Table.Cell data-label="Último ingreso">{formatDateTime(u.last_login_at)}</Table.Cell>
                  {/* Editar, desactivar y restablecer es del Administrador, el Líder y el Back de Accesos. */}
                  {managesAll && (
                    <Table.Cell collapsing textAlign="right" className="tt-rt-actions">
                      <Button size="tiny" basic onClick={() => openEdit(u)} disabled={busyId != null}>
                        Editar
                      </Button>
                      <Button size="tiny" basic onClick={() => setConfirmReset(u)} disabled={busyId != null}>
                        Restablecer contraseña
                      </Button>
                      <Button size="tiny" basic onClick={() => void toggleActive(u)} disabled={busyId != null}>
                        {u.is_active ? 'Desactivar' : 'Activar'}
                      </Button>
                    </Table.Cell>
                  )}
                </Table.Row>
              ))}
            </Table.Body>
          </Table>
        )}
        {totalPages > 1 && (
          <div className="tt-users-pages">
            <Pagination
              className="tt-pagination"
              aria-label="Páginas de usuarios"
              activePage={filters.page}
              totalPages={totalPages}
              siblingRange={1}
              boundaryRange={1}
              firstItem={null}
              lastItem={null}
              prevItem={{ content: <Icon name="angle left" />, icon: true, 'aria-label': 'Página anterior' }}
              nextItem={{ content: <Icon name="angle right" />, icon: true, 'aria-label': 'Página siguiente' }}
              onPageChange={(_, d) => setFilters((f) => ({ ...f, page: Number(d.activePage) }))}
            />
          </div>
        )}
      </Segment>
      )}

      <Modal open={open} onClose={() => !saving && setOpen(false)} size="tiny" closeIcon>
        <Modal.Header>Nuevo usuario</Modal.Header>
        <Modal.Content>
          <Form id="tt-user-form" onSubmit={create} error={!!formError}>
            <Form.Input
              id="tt-usuarios-nombre-completo"
              required
              label="Nombre completo"
              value={fullName}
              maxLength={80}
              onChange={(_, d) => setFullName(d.value)}
              error={fields.full_name || undefined}
            />
            <Form.Input
              id="tt-usuarios-usuario"
              required
              label="Cédula"
              placeholder="Solo números, sin puntos"
              inputMode="numeric"
              value={username}
              autoComplete="off"
              onChange={(_, d) => setUsername(normalizeCedula(d.value))}
              error={(username !== '' && !validCedula(username) ? CEDULA_RULE : fields.username) || undefined}
            />
            <Form.Input
              id="tt-usuarios-correo"
              required
              type="email"
              label="Correo"
              placeholder="nombre@correo.com"
              inputMode="email"
              autoComplete="off"
              maxLength={254}
              value={email}
              onChange={(_, d) => setEmail(d.value)}
              error={(email.trim() !== '' && !validEmail(normalizeEmail(email)) ? EMAIL_RULE : fields.email) || undefined}
            />
            <Form.Select
              id="tt-usuarios-rol"
              required
              label="Rol"
              placeholder="Selecciona"
              options={roles.map((r) => ({ key: r, value: r, text: ROLE_LABEL[r] }))}
              value={role}
              disabled={roles.length === 1}
              onChange={(_, d) => setRole(d.value as Role)}
            />
            {needsTienda && (
              <Form.Select
                id="tt-usuarios-regional"
                required
                label="Regional"
                placeholder="Selecciona"
                options={regionalOptions}
                value={regionalId ?? ''}
                onChange={(_, d) => pickRegional(Number(d.value))}
              />
            )}
            {needsTienda && (
              <Form.Select
                id="tt-usuarios-tienda"
                required
                label="Tienda"
                placeholder={regionalId == null ? 'Elige primero la regional' : 'Selecciona'}
                options={tiendaOptions}
                value={tiendaElegida ?? ''}
                disabled={tiendaOptions.length <= 1}
                onChange={(_, d) => setTiendaId(Number(d.value))}
                error={fields.tienda_id || undefined}
              />
            )}
            {needsTienda && (
              <p className="tt-hint">La regional define qué solicitudes ve el usuario en Búsqueda e Informes.</p>
            )}
            {needsEntidad && (
              <Form.Select
                id="tt-usuarios-entidad-call"
                required
                label="Entidad"
                placeholder="Selecciona"
                options={entidadCallOptions(role)}
                value={entidadCall}
                disabled={!managesAll}
                onChange={(_, d) => setEntidadCall(String(d.value))}
                error={fields.entidad_call_id || undefined}
              />
            )}
            {needsEntidad && (
              <Form.Select
                id="tt-usuarios-entidad"
                required
                label="Operación"
                placeholder="Selecciona"
                options={entidadOptions}
                value={entidad}
                disabled={!managesAll}
                onChange={(_, d) => setEntidad(String(d.value))}
                error={fields.entidad_id || undefined}
              />
            )}
            {needsEntidad && (
              <p className="tt-hint">
                {managesAll
                  ? 'La entidad es la empresa a la que pertenece el usuario: solo ve las gestiones, los asesores y los informes de su entidad. La operación define qué solicitudes le llegan.'
                  : 'El asesor queda en tu entidad y tu operación.'}
              </p>
            )}
            <p className="tt-hint">
              La cédula es el usuario con el que la persona ingresa. Se genera una contraseña temporal que deberá
              cambiar en su primer ingreso. Al correo le llegan los avisos de la mesa de ayuda.
            </p>
            <Message error size="small" content={formError} />
          </Form>
        </Modal.Content>
        <Modal.Actions>
          <Button basic onClick={() => setOpen(false)} disabled={saving}>
            Cancelar
          </Button>
          <Button
            primary
            type="submit"
            form="tt-user-form"
            loading={saving}
            disabled={
              saving ||
              !validCedula(username) ||
              !fullName.trim() ||
              !validEmail(normalizeEmail(email)) ||
              !role ||
              (needsTienda && !tiendaElegida) ||
              (needsEntidad && (entidad === '' || entidadCall === ''))
            }
          >
            Crear usuario
          </Button>
        </Modal.Actions>
      </Modal>

      <Modal open={!!credentials} size="tiny" closeOnDimmerClick={false}>
        <Modal.Header>{credentials?.title}</Modal.Header>
        <Modal.Content>
          <p>Entrega estos datos al usuario. La contraseña temporal no se volverá a mostrar.</p>
          <Segment className="tt-credentials">
            <div>
              <span className="tt-field-label">Cédula (usuario de ingreso)</span>
              <code>{credentials?.username}</code>
            </div>
            <div>
              <span className="tt-field-label">Contraseña temporal</span>
              <code>{credentials?.password}</code>
            </div>
          </Segment>
          <Button basic size="small" onClick={() => void copy()}>
            <Icon name={copied ? 'check' : 'copy outline'} />
            {copied ? 'Copiada' : 'Copiar contraseña'}
          </Button>
        </Modal.Content>
        <Modal.Actions>
          <Button primary onClick={() => setCredentials(null)}>
            Listo
          </Button>
        </Modal.Actions>
      </Modal>

      <Modal open={!!editing} onClose={() => !saving && setEditing(null)} size="tiny" closeIcon>
        <Modal.Header>Editar usuario</Modal.Header>
        <Modal.Content>
          <Form id="tt-user-edit-form" onSubmit={saveEdit} error={!!editError}>
            <Form.Input
              id="tt-usuarios-editar-nombre"
              required
              label="Nombre completo"
              value={editName}
              maxLength={80}
              onChange={(_, d) => setEditName(d.value)}
              error={editFields.full_name || undefined}
            />
            <Form.Input
              id="tt-usuarios-editar-cedula"
              required
              label="Cédula"
              placeholder="Solo números, sin puntos"
              inputMode="numeric"
              value={editCedula}
              autoComplete="off"
              onChange={(_, d) => setEditCedula(normalizeCedula(d.value))}
              error={(editCedula !== '' && !validCedula(editCedula) ? CEDULA_RULE : editFields.username) || undefined}
            />
            <Form.Input
              id="tt-usuarios-editar-correo"
              required
              type="email"
              label="Correo"
              placeholder="nombre@correo.com"
              inputMode="email"
              autoComplete="off"
              maxLength={254}
              value={editEmail}
              onChange={(_, d) => setEditEmail(d.value)}
              error={
                (editEmail.trim() !== '' && !validEmail(normalizeEmail(editEmail)) ? EMAIL_RULE : editFields.email) || undefined
              }
            />
            {isAdmin && editing && (
              <Form.Select
                id="tt-usuarios-editar-rol"
                required
                label="Rol"
                options={roles.map((r) => ({ key: r, value: r, text: ROLE_LABEL[r] }))}
                value={editRole}
                onChange={(_, d) => pickEditRole(d.value as Role)}
                error={editFields.role || undefined}
              />
            )}
            {editNeedsTienda && (
              <Form.Select
                id="tt-usuarios-editar-regional"
                required
                label="Regional"
                placeholder="Selecciona"
                options={regionalOptions}
                value={editRegionalId ?? ''}
                onChange={(_, d) => {
                  setEditRegionalId(Number(d.value));
                  setEditTiendaId(null);
                }}
              />
            )}
            {editNeedsTienda && (
              <Form.Select
                id="tt-usuarios-editar-tienda"
                required
                label="Tienda"
                placeholder={editRegionalId == null ? 'Elige primero la regional' : 'Selecciona'}
                options={editTiendaOptions}
                value={editTiendaElegida ?? ''}
                disabled={editTiendaOptions.length <= 1}
                onChange={(_, d) => setEditTiendaId(Number(d.value))}
                error={editFields.tienda_id || undefined}
              />
            )}
            {editUsesEntidad && (
              <Form.Select
                id="tt-usuarios-editar-entidad-call"
                required
                label="Entidad"
                placeholder="Sin entidad asignada"
                options={entidadCallOptions(editRole)}
                value={editEntidadCall}
                onChange={(_, d) => setEditEntidadCall(String(d.value))}
                error={editFields.entidad_call_id || undefined}
              />
            )}
            {editUsesEntidad && (
              <Form.Select
                id="tt-usuarios-editar-entidad"
                required
                label="Operación"
                placeholder="Sin operación asignada"
                options={entidadOptions}
                value={editEntidad}
                onChange={(_, d) => setEditEntidad(String(d.value))}
                error={editFields.entidad_id || undefined}
              />
            )}
            {editRoleChanged && editing && (
              <Message
                visible
                warning
                size="small"
                id="tt-usuarios-editar-aviso-rol"
                content={`${editing.full_name} pasa de ${ROLE_LABEL[editing.role]} a ${ROLE_LABEL[editRole as Role]}. Se cierran sus sesiones: vuelve a ingresar con la misma contraseña y ve los módulos del rol nuevo. Si tiene gestiones abiertas, vuelven a la cola.`}
              />
            )}
            <p className="tt-hint">
              {editing && !editRoleChanged && usesEntidad(editing.role)
                ? editing.entidad_call_id == null || (editing.entidad_id == null && !me.mixto_enabled)
                  ? 'A este usuario le falta la entidad o la operación: no verá solicitudes hasta que se las asignes. El cambio aplica de inmediato. '
                  : 'El cambio de entidad u operación aplica de inmediato: sus gestiones abiertas pasan con él a la entidad nueva y deja de ver las de la anterior. '
                : ''}
              Si cambias la cédula, la persona ingresa con la nueva y la misma contraseña.
            </p>
            <Message error size="small" content={editError} />
          </Form>
        </Modal.Content>
        <Modal.Actions>
          <Button basic onClick={() => setEditing(null)} disabled={saving}>
            Cancelar
          </Button>
          <Button
            primary
            type="submit"
            form="tt-user-edit-form"
            loading={saving}
            disabled={
              saving ||
              !validCedula(editCedula) ||
              !editName.trim() ||
              !validEmail(normalizeEmail(editEmail)) ||
              (editNeedsTienda && !editTiendaElegida) ||
              (editRoleChanged && editUsesEntidad && (editEntidad === '' || editEntidadCall === ''))
            }
          >
            Guardar cambios
          </Button>
        </Modal.Actions>
      </Modal>

      <Confirm
        open={!!confirmReset}
        size="tiny"
        header="Restablecer contraseña"
        content={`Se generará una contraseña temporal para ${confirmReset?.full_name ?? ''}, se cerrarán sus sesiones y se quitará cualquier bloqueo.`}
        cancelButton="Cancelar"
        confirmButton="Restablecer"
        onCancel={() => setConfirmReset(null)}
        onConfirm={() => confirmReset && void resetPassword(confirmReset)}
      />
    </div>
  );
}
