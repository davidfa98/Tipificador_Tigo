import { useCallback, useEffect, useState, type FormEvent } from 'react';
import { Button, Confirm, Form, Icon, Label, Message, Modal, Segment, Table } from 'semantic-ui-react';
import { ApiError, errorMessage, get, patch, post } from '../api/client';
import type { Role, UserView } from '../api/types';
import { useUser } from '../auth/AuthContext';
import PageHeader from '../components/PageHeader';
import { ROLE_LABEL, formatDateTime } from '../lib/format';
import { useCatalogs } from '../lib/useCatalogs';

const NEEDS_TIENDA: Role[] = ['ASESOR_TIENDA', 'SUPERVISOR_TIENDA'];

interface Credentials {
  username: string;
  password: string;
  title: string;
}

export default function Usuarios() {
  const me = useUser();
  const { catalogs } = useCatalogs();
  const roles = me.creatable_roles;
  const [users, setUsers] = useState<UserView[] | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [busyId, setBusyId] = useState<number | null>(null);

  const [open, setOpen] = useState(false);
  const [username, setUsername] = useState('');
  const [fullName, setFullName] = useState('');
  const [role, setRole] = useState<Role | ''>(roles.length === 1 ? roles[0] : '');
  const [tiendaId, setTiendaId] = useState<number | null>(null);
  const [fields, setFields] = useState<Record<string, string>>({});
  const [formError, setFormError] = useState<string | null>(null);
  const [saving, setSaving] = useState(false);

  const [credentials, setCredentials] = useState<Credentials | null>(null);
  const [copied, setCopied] = useState(false);
  const [confirmReset, setConfirmReset] = useState<UserView | null>(null);

  // Un Supervisor Tienda solo crea asesores de su propia tienda.
  const fixedTienda = me.role === 'SUPERVISOR_TIENDA' ? me.tienda_id : null;
  const needsTienda = role !== '' && NEEDS_TIENDA.includes(role);

  const load = useCallback(() => {
    get<{ users: UserView[] }>('/api/users')
      .then((r) => {
        setUsers(r.users);
        setError(null);
      })
      .catch((e) => setError(errorMessage(e)));
  }, []);
  useEffect(load, [load]);

  const openCreate = () => {
    setUsername('');
    setFullName('');
    setRole(roles.length === 1 ? roles[0] : '');
    setTiendaId(fixedTienda);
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
        role,
        tienda_id: needsTienda ? tiendaId : null,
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
        subtitle={`Puedes crear y administrar: ${roles.map((r) => ROLE_LABEL[r]).join(', ')}${fixedTienda && me.tienda ? ` de la tienda ${me.tienda}` : ''}.`}
      >
        <Button className="tt-hero-button" onClick={openCreate}>
          <Icon name="user plus" />
          Nuevo usuario
        </Button>
      </PageHeader>

      {error && <Message negative content={error} onDismiss={() => setError(null)} />}

      <Segment className="tt-card" loading={!users}>
        {users && users.length === 0 ? (
          <div className="tt-empty">
            <Icon name="users" size="big" />
            <p>Aún no hay usuarios a tu cargo.</p>
          </div>
        ) : (
          <Table compact basic="very" unstackable className="tt-rtable">
            <Table.Header>
              <Table.Row>
                <Table.HeaderCell>Nombre</Table.HeaderCell>
                <Table.HeaderCell>Usuario</Table.HeaderCell>
                <Table.HeaderCell>Rol</Table.HeaderCell>
                <Table.HeaderCell>Tienda</Table.HeaderCell>
                <Table.HeaderCell>Estado</Table.HeaderCell>
                <Table.HeaderCell>Último ingreso</Table.HeaderCell>
                <Table.HeaderCell />
              </Table.Row>
            </Table.Header>
            <Table.Body>
              {users?.map((u) => (
                <Table.Row key={u.id} disabled={busyId === u.id}>
                  <Table.Cell className="tt-rt-title">{u.full_name}</Table.Cell>
                  <Table.Cell data-label="Usuario">{u.username}</Table.Cell>
                  <Table.Cell data-label="Rol">{ROLE_LABEL[u.role]}</Table.Cell>
                  <Table.Cell data-label="Tienda">{u.tienda ?? '—'}</Table.Cell>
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
                  <Table.Cell collapsing textAlign="right" className="tt-rt-actions">
                    <Button size="tiny" basic onClick={() => setConfirmReset(u)} disabled={busyId != null}>
                      Restablecer contraseña
                    </Button>
                    <Button size="tiny" basic onClick={() => void toggleActive(u)} disabled={busyId != null}>
                      {u.is_active ? 'Desactivar' : 'Activar'}
                    </Button>
                  </Table.Cell>
                </Table.Row>
              ))}
            </Table.Body>
          </Table>
        )}
      </Segment>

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
              label="Usuario"
              placeholder="nombre.apellido"
              value={username}
              maxLength={40}
              autoCapitalize="none"
              onChange={(_, d) => setUsername(d.value.toLowerCase().replace(/\s/g, ''))}
              error={fields.username || undefined}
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
              id="tt-usuarios-tienda"
                required
                label="Tienda"
                placeholder="Selecciona"
                options={(catalogs?.TIENDA ?? []).map((t) => ({ key: t.id, value: t.id, text: t.label }))}
                value={tiendaId ?? ''}
                disabled={fixedTienda != null}
                onChange={(_, d) => setTiendaId(Number(d.value))}
                error={fields.tienda_id || undefined}
              />
            )}
            <p className="tt-hint">
              Se genera una contraseña temporal. El usuario deberá cambiarla en su primer ingreso.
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
            disabled={saving || !username || !fullName.trim() || !role || (needsTienda && !tiendaId)}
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
              <span className="tt-field-label">Usuario</span>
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
