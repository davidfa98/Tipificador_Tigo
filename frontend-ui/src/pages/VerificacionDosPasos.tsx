import { useCallback, useEffect, useRef, useState } from 'react';
import { Button, Checkbox, Confirm, Header, Icon, Input, Label, Message, Pagination, Popup, Segment, Table } from 'semantic-ui-react';
import { del, errorMessage, get, post, put } from '../api/client';
import type { MfaAuditPage, MfaRoleSetting, MfaUser, MfaUsersPage, Role } from '../api/types';
import { useUser } from '../auth/AuthContext';
import { MFA_ACCION_LABEL, ROLE_LABEL, formatDateTime, roleLabel } from '../lib/format';

const AUDIT_PAGE_SIZE = 10;
const SEARCH_DELAY_MS = 350;

type Pending =
  | { kind: 'role'; role: Role; required: boolean }
  | { kind: 'exclude'; user: MfaUser }
  | { kind: 'include'; user: MfaUser }
  | { kind: 'reset'; user: MfaUser };

/**
 * Verificación en dos pasos, en el módulo Usuarios (solo Administrador y
 * Líder): un interruptor por rol, la lista de exclusión, el reinicio de la
 * verificación de una persona y el historial de todo. El servidor exige lo
 * mismo: cualquier otro rol recibe 403.
 */
export default function VerificacionDosPasos() {
  const me = useUser();
  const [roles, setRoles] = useState<MfaRoleSetting[] | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [done, setDone] = useState<string | null>(null);
  const [pending, setPending] = useState<Pending | null>(null);
  const [busy, setBusy] = useState(false);

  // Búsqueda: sin texto se ve la lista de exclusión; con texto, cualquier usuario.
  const [search, setSearch] = useState('');
  const [q, setQ] = useState('');
  const [page, setPage] = useState(1);
  const [users, setUsers] = useState<MfaUsersPage | null>(null);
  const [loadingUsers, setLoadingUsers] = useState(false);
  const seq = useRef(0);

  const [audit, setAudit] = useState<MfaAuditPage | null>(null);
  const [auditPage, setAuditPage] = useState(1);

  useEffect(() => {
    get<{ roles: MfaRoleSetting[] }>('/api/mfa/settings')
      .then((r) => setRoles(r.roles))
      .catch((e) => setError(errorMessage(e)));
  }, []);

  const loadUsers = useCallback(() => {
    const n = ++seq.current;
    const params = new URLSearchParams({ page: String(page) });
    if (q) params.set('q', q);
    else params.set('excluidos', 'true');
    setLoadingUsers(true);
    get<MfaUsersPage>(`/api/mfa/users?${params}`)
      .then((r) => {
        if (n !== seq.current) return;
        setUsers(r);
        setLoadingUsers(false);
      })
      .catch((e) => {
        if (n !== seq.current) return;
        setError(errorMessage(e));
        setLoadingUsers(false);
      });
  }, [q, page]);
  useEffect(loadUsers, [loadUsers]);

  useEffect(() => {
    const timer = window.setTimeout(() => {
      const text = search.trim();
      if (text !== q) {
        setQ(text);
        setPage(1);
      }
    }, SEARCH_DELAY_MS);
    return () => window.clearTimeout(timer);
  }, [search, q]);

  const loadAudit = useCallback((p: number) => {
    get<MfaAuditPage>(`/api/mfa/audit?page=${p}&page_size=${AUDIT_PAGE_SIZE}`)
      .then(setAudit)
      .catch(() => undefined);
  }, []);
  useEffect(() => loadAudit(auditPage), [loadAudit, auditPage]);

  const refreshAudit = () => {
    setAuditPage(1);
    loadAudit(1);
  };

  const confirm = async () => {
    if (!pending || busy) return;
    setBusy(true);
    setError(null);
    setDone(null);
    try {
      switch (pending.kind) {
        case 'role': {
          const r = await put<{ roles: MfaRoleSetting[] }>('/api/mfa/roles', { roles: { [pending.role]: pending.required } });
          setRoles(r.roles);
          setDone(
            pending.required
              ? `Desde su siguiente ingreso, ${ROLE_LABEL[pending.role]} entra con contraseña y código del celular.`
              : `${ROLE_LABEL[pending.role]} ya no necesita el código del celular para entrar.`,
          );
          break;
        }
        case 'exclude':
          await post('/api/mfa/exclusions', { user_id: pending.user.id });
          setDone(`${pending.user.full_name} quedó en la lista de exclusión: entra solo con su contraseña.`);
          break;
        case 'include':
          await del(`/api/mfa/exclusions/${pending.user.id}`);
          setDone(`${pending.user.full_name} salió de la lista de exclusión.`);
          break;
        case 'reset':
          await post(`/api/mfa/users/${pending.user.id}/reset`);
          setDone(
            `Se reinició la verificación de ${pending.user.full_name}. En su siguiente ingreso verá un QR nuevo para configurar su celular.`,
          );
          break;
      }
      loadUsers();
      refreshAudit();
    } catch (e) {
      setError(errorMessage(e));
    } finally {
      setBusy(false);
      setPending(null);
    }
  };

  const confirmText = (): { header: string; content: string; button: string } => {
    if (!pending) return { header: '', content: '', button: '' };
    switch (pending.kind) {
      case 'role':
        return pending.required
          ? {
              header: 'Exigir la verificación',
              content: `Los usuarios con rol ${ROLE_LABEL[pending.role]} tendrán que usar el código del celular desde su siguiente ingreso. La primera vez verán un QR para configurarlo. Quien esté en la lista de exclusión no se verá afectado.`,
              button: 'Exigir',
            }
          : {
              header: 'Dejar de exigir la verificación',
              content: `Los usuarios con rol ${ROLE_LABEL[pending.role]} entrarán solo con su contraseña. Su configuración del celular se conserva por si la vuelves a exigir.`,
              button: 'Dejar de exigir',
            };
      case 'exclude':
        return {
          header: 'Agregar a la lista de exclusión',
          content: `A ${pending.user.full_name} no se le pedirá el código del celular, aunque su rol lo exija.`,
          button: 'Excluir',
        };
      case 'include':
        return {
          header: 'Quitar de la lista de exclusión',
          content: `A ${pending.user.full_name} se le volverá a pedir el código del celular si su rol lo exige.`,
          button: 'Quitar',
        };
      case 'reset':
        return {
          header: 'Reiniciar la verificación',
          content: `Se borrará la configuración del celular y los códigos de respaldo de ${pending.user.full_name}, se cerrarán sus sesiones y se quitará cualquier bloqueo. En su siguiente ingreso verá un QR nuevo.`,
          button: 'Reiniciar',
        };
    }
  };
  const text = confirmText();

  const userPages = users ? Math.max(1, Math.ceil(users.total / users.page_size)) : 1;
  const auditPages = audit ? Math.max(1, Math.ceil(audit.total / audit.page_size)) : 1;

  return (
    <>
      {error && <Message negative content={error} onDismiss={() => setError(null)} />}
      {done && <Message positive content={done} onDismiss={() => setDone(null)} />}

      <Segment className="tt-card" loading={!roles && !error}>
        <Header as="h3" className="tt-card-title">
          <Icon name="mobile alternate" />
          <Header.Content>
            Verificación en dos pasos por rol
            <Header.Subheader>
              Con el interruptor encendido, el rol entra con su contraseña y un código de 6 dígitos de Google
              Authenticator o Microsoft Authenticator.
            </Header.Subheader>
          </Header.Content>
        </Header>
        {roles && (
          <Table compact basic="very" unstackable className="tt-rtable tt-mfa-roles">
            <Table.Header>
              <Table.Row>
                <Table.HeaderCell>Rol</Table.HeaderCell>
                <Table.HeaderCell>Exigir verificación</Table.HeaderCell>
              </Table.Row>
            </Table.Header>
            <Table.Body>
              {roles.map((r) => {
                const toggle = (
                  <span className="tt-mfa-toggle">
                    <Checkbox
                      toggle
                      id={`tt-mfa-rol-${r.role}`}
                      aria-label={`Exigir verificación a ${ROLE_LABEL[r.role]}`}
                      checked={r.required}
                      disabled={r.locked || busy}
                      onChange={(_, d) => setPending({ kind: 'role', role: r.role, required: !!d.checked })}
                    />
                    <span className={r.required ? 'tt-mfa-on' : 'tt-mfa-off'}>{r.required ? 'Obligatoria' : 'Apagada'}</span>
                    {r.locked && <Icon name="lock" className="tt-perm-lock" aria-hidden="true" />}
                  </span>
                );
                return (
                  <Table.Row key={r.role}>
                    <Table.Cell className="tt-rt-title">{ROLE_LABEL[r.role]}</Table.Cell>
                    <Table.Cell data-label="Exigir verificación">
                      {r.locked ? <Popup content={r.reason} trigger={toggle} position="top center" size="small" /> : toggle}
                    </Table.Cell>
                  </Table.Row>
                );
              })}
            </Table.Body>
          </Table>
        )}
        <p className="tt-hint">
          <Icon name="info circle" />
          Aplica desde el siguiente ingreso de cada persona; quien ya tiene la sesión abierta sigue trabajando. La del
          Administrador es obligatoria y no se puede apagar.
        </p>
      </Segment>

      <Segment className="tt-card">
        <Header as="h3" className="tt-card-title">
          <Icon name="user secret" />
          <Header.Content>
            Lista de exclusión y reinicio
            <Header.Subheader>
              A quien esté en la lista no se le pide el código aunque su rol lo exija. Si alguien perdió el celular,
              reinicia su verificación.
            </Header.Subheader>
          </Header.Content>
        </Header>
        <div className="tt-users-tools">
          <Input
            id="tt-mfa-buscar"
            className="tt-users-search"
            icon={
              search ? (
                <Icon name="close" link aria-label="Borrar la búsqueda" onClick={() => setSearch('')} />
              ) : (
                <Icon name="search" />
              )
            }
            loading={loadingUsers && !!users && !search}
            placeholder="Buscar a cualquier usuario por nombre o cédula"
            aria-label="Buscar usuarios por nombre o cédula"
            autoComplete="off"
            maxLength={80}
            value={search}
            onChange={(_, d) => setSearch(d.value)}
          />
        </div>
        <p className="tt-users-count" role="status" aria-live="polite">
          {q
            ? users && `${users.total === 0 ? 'Sin resultados' : `${users.total} ${users.total === 1 ? 'usuario' : 'usuarios'}`}`
            : users && `En la lista de exclusión: ${users.total}`}
        </p>
        {users && users.users.length === 0 ? (
          <div className="tt-empty">
            <Icon name={q ? 'search' : 'shield alternate'} size="big" />
            <p>
              {q
                ? 'Ningún usuario coincide con la búsqueda.'
                : 'Nadie está en la lista de exclusión. Busca a una persona para agregarla o para reiniciar su verificación.'}
            </p>
          </div>
        ) : (
          <Table compact basic="very" unstackable className="tt-rtable">
            <Table.Header>
              <Table.Row>
                <Table.HeaderCell>Nombre</Table.HeaderCell>
                <Table.HeaderCell>Rol</Table.HeaderCell>
                <Table.HeaderCell>Celular</Table.HeaderCell>
                <Table.HeaderCell>Al ingresar</Table.HeaderCell>
                <Table.HeaderCell />
              </Table.Row>
            </Table.Header>
            <Table.Body>
              {users?.users.map((u) => {
                const isAdmin = u.role === 'ADMINISTRADOR';
                const canReset = !isAdmin || me.role === 'ADMINISTRADOR';
                return (
                  <Table.Row key={u.id} disabled={!u.is_active}>
                    <Table.Cell className="tt-rt-title">
                      {u.full_name}
                      <div className="tt-sub">
                        {u.username}
                        {!u.is_active && ' · Inactivo'}
                      </div>
                    </Table.Cell>
                    <Table.Cell data-label="Rol">{roleLabel(u.role)}</Table.Cell>
                    <Table.Cell data-label="Celular">
                      {u.enrolled_at ? (
                        <>
                          <Label size="small" className="tt-estado tt-estado-gestionado">
                            Configurado
                          </Label>
                          <div className="tt-sub">
                            {formatDateTime(u.enrolled_at)} · {u.backup_codes_left}{' '}
                            {u.backup_codes_left === 1 ? 'código de respaldo' : 'códigos de respaldo'}
                          </div>
                        </>
                      ) : (
                        <Label size="small">Sin configurar</Label>
                      )}
                    </Table.Cell>
                    <Table.Cell data-label="Al ingresar">
                      {u.required ? 'Contraseña y código' : 'Solo contraseña'}
                      {u.excluded && (
                        <div className="tt-sub">
                          En la lista de exclusión{u.excluded_by ? ` (por ${u.excluded_by}, ${formatDateTime(u.excluded_at)})` : ''}
                        </div>
                      )}
                    </Table.Cell>
                    <Table.Cell collapsing textAlign="right" className="tt-rt-actions">
                      {u.excluded ? (
                        <Button size="tiny" basic onClick={() => setPending({ kind: 'include', user: u })} disabled={busy}>
                          Quitar de la lista
                        </Button>
                      ) : isAdmin ? (
                        <Popup
                          content="El Administrador no puede quedar en la lista de exclusión."
                          size="small"
                          trigger={
                            <span>
                              <Button size="tiny" basic disabled>
                                Excluir
                              </Button>
                            </span>
                          }
                        />
                      ) : (
                        <Button size="tiny" basic onClick={() => setPending({ kind: 'exclude', user: u })} disabled={busy}>
                          Excluir
                        </Button>
                      )}
                      {canReset ? (
                        <Button size="tiny" basic onClick={() => setPending({ kind: 'reset', user: u })} disabled={busy}>
                          Reiniciar verificación
                        </Button>
                      ) : (
                        <Popup
                          content="Solo un Administrador puede reiniciar la verificación de otro Administrador."
                          size="small"
                          trigger={
                            <span>
                              <Button size="tiny" basic disabled>
                                Reiniciar verificación
                              </Button>
                            </span>
                          }
                        />
                      )}
                    </Table.Cell>
                  </Table.Row>
                );
              })}
            </Table.Body>
          </Table>
        )}
        {userPages > 1 && (
          <div className="tt-users-pages">
            <Pagination
              className="tt-pagination"
              aria-label="Páginas de usuarios"
              activePage={page}
              totalPages={userPages}
              siblingRange={1}
              boundaryRange={1}
              firstItem={null}
              lastItem={null}
              prevItem={{ content: <Icon name="angle left" />, icon: true, 'aria-label': 'Página anterior' }}
              nextItem={{ content: <Icon name="angle right" />, icon: true, 'aria-label': 'Página siguiente' }}
              onPageChange={(_, d) => setPage(Number(d.activePage))}
            />
          </div>
        )}
      </Segment>

      <Segment className="tt-card" loading={!audit}>
        <Header as="h3" className="tt-card-title">
          <Icon name="history" />
          <Header.Content>
            Historial de la verificación
            <Header.Subheader>
              Cambios por rol, lista de exclusión, reinicios, enrolamientos y uso de códigos de respaldo
            </Header.Subheader>
          </Header.Content>
        </Header>
        {audit && audit.items.length === 0 ? (
          <p className="tt-hint">Todavía no hay registros.</p>
        ) : (
          <Table compact basic="very" unstackable className="tt-rtable">
            <Table.Header>
              <Table.Row>
                <Table.HeaderCell>Qué pasó</Table.HeaderCell>
                <Table.HeaderCell>Sobre</Table.HeaderCell>
                <Table.HeaderCell>Quién</Table.HeaderCell>
                <Table.HeaderCell>Cuándo</Table.HeaderCell>
              </Table.Row>
            </Table.Header>
            <Table.Body>
              {audit?.items.map((a) => (
                <Table.Row key={a.id}>
                  <Table.Cell className="tt-rt-title">
                    {MFA_ACCION_LABEL[a.accion] ?? a.accion}
                    {a.detalle && <div className="tt-sub">{a.detalle}</div>}
                  </Table.Cell>
                  <Table.Cell data-label="Sobre">
                    {a.target ? (
                      <>
                        {a.target}
                        <div className="tt-sub">
                          {a.target_username}
                          {a.role ? ` · ${roleLabel(a.role)}` : ''}
                        </div>
                      </>
                    ) : (
                      `Rol ${roleLabel(a.role)}`
                    )}
                  </Table.Cell>
                  <Table.Cell data-label="Quién">
                    {a.actor}
                    <div className="tt-sub">{a.actor_username}</div>
                  </Table.Cell>
                  <Table.Cell data-label="Cuándo">
                    {formatDateTime(a.created_at)}
                    {a.ip && <div className="tt-sub">IP {a.ip}</div>}
                  </Table.Cell>
                </Table.Row>
              ))}
            </Table.Body>
          </Table>
        )}
        {auditPages > 1 && (
          <div className="tt-users-pages">
            <Pagination
              className="tt-pagination"
              aria-label="Páginas del historial"
              activePage={auditPage}
              totalPages={auditPages}
              siblingRange={1}
              boundaryRange={1}
              firstItem={null}
              lastItem={null}
              prevItem={{ content: <Icon name="angle left" />, icon: true, 'aria-label': 'Página anterior' }}
              nextItem={{ content: <Icon name="angle right" />, icon: true, 'aria-label': 'Página siguiente' }}
              onPageChange={(_, d) => setAuditPage(Number(d.activePage))}
            />
          </div>
        )}
      </Segment>

      <Confirm
        open={!!pending}
        size="tiny"
        header={text.header}
        content={text.content}
        cancelButton="Cancelar"
        confirmButton={{ content: text.button, primary: true, loading: busy, disabled: busy }}
        onCancel={() => !busy && setPending(null)}
        onConfirm={() => void confirm()}
      />
    </>
  );
}
