import { useCallback, useEffect, useMemo, useState } from 'react';
import { Button, Checkbox, Header, Icon, Message, Modal, Pagination, Popup, Segment, Table } from 'semantic-ui-react';
import { errorMessage, get, put } from '../api/client';
import type { Module, PermissionAuditPage, PermissionsView, Role } from '../api/types';
import { MODULE_LABEL, ROLE_LABEL, formatDateTime, roleLabel } from '../lib/format';

type Matrix = PermissionsView['matrix'];

interface Change {
  role: Role;
  module: Module;
  allowed: boolean;
}

const AUDIT_PAGE_SIZE = 10;

/**
 * Roles y permisos: matriz de roles contra módulos que configura el
 * Administrador. Los permisos se guardan en la base de datos, el servidor los
 * valida en cada petición y cada cambio queda en el historial.
 */
export default function RolesPermisos() {
  const [view, setView] = useState<PermissionsView | null>(null);
  const [draft, setDraft] = useState<Matrix | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [saved, setSaved] = useState<string | null>(null);
  const [saving, setSaving] = useState(false);
  const [confirming, setConfirming] = useState(false);
  const [audit, setAudit] = useState<PermissionAuditPage | null>(null);
  const [auditPage, setAuditPage] = useState(1);

  const apply = (v: PermissionsView) => {
    setView(v);
    setDraft(structuredClone(v.matrix));
  };

  useEffect(() => {
    get<PermissionsView>('/api/permissions')
      .then(apply)
      .catch((e) => setError(errorMessage(e)));
  }, []);

  const loadAudit = useCallback((page: number) => {
    get<PermissionAuditPage>(`/api/permissions/audit?page=${page}&page_size=${AUDIT_PAGE_SIZE}`)
      .then(setAudit)
      .catch(() => undefined);
  }, []);
  useEffect(() => loadAudit(auditPage), [loadAudit, auditPage]);

  const changes = useMemo<Change[]>(() => {
    if (!view || !draft) return [];
    const out: Change[] = [];
    for (const role of view.roles) {
      for (const module of view.modules) {
        if (draft[role][module] !== view.matrix[role][module]) out.push({ role, module, allowed: draft[role][module] });
      }
    }
    return out;
  }, [view, draft]);

  const toggle = (role: Role, module: Module, allowed: boolean) => {
    setSaved(null);
    setDraft((d) => (d ? { ...d, [role]: { ...d[role], [module]: allowed } } : d));
  };

  const save = async () => {
    if (saving || changes.length === 0) return;
    setSaving(true);
    setError(null);
    try {
      const matrix: Partial<Record<Role, Partial<Record<Module, boolean>>>> = {};
      for (const c of changes) matrix[c.role] = { ...matrix[c.role], [c.module]: c.allowed };
      const res = await put<PermissionsView>('/api/permissions', { matrix });
      apply(res);
      setSaved(
        `${res.changes === 1 ? 'Se guardó 1 cambio' : `Se guardaron ${res.changes ?? changes.length} cambios`}. Ya aplica para todos los usuarios de esos roles.`,
      );
      setAuditPage(1);
      loadAudit(1);
    } catch (e) {
      setError(errorMessage(e));
    } finally {
      setSaving(false);
      setConfirming(false);
    }
  };

  const auditPages = audit ? Math.max(1, Math.ceil(audit.total / audit.page_size)) : 1;

  return (
    <>
      {error && <Message negative content={error} onDismiss={() => setError(null)} />}
      {saved && <Message positive content={saved} onDismiss={() => setSaved(null)} />}

      <Segment className="tt-card" loading={!view && !error}>
        <Header as="h3" className="tt-card-title">
          <Icon name="key" />
          <Header.Content>
            Roles y permisos
            <Header.Subheader>
              Marca qué módulos usa cada rol. El servidor valida estos permisos en cada petición, no solo el menú.
            </Header.Subheader>
          </Header.Content>
        </Header>

        {view && draft && (
          <>
            <Table compact basic="very" unstackable className="tt-rtable tt-perms">
              <Table.Header>
                <Table.Row>
                  <Table.HeaderCell>Rol</Table.HeaderCell>
                  {view.modules.map((m) => (
                    <Table.HeaderCell key={m} textAlign="center">
                      {MODULE_LABEL[m]}
                    </Table.HeaderCell>
                  ))}
                </Table.Row>
              </Table.Header>
              <Table.Body>
                {view.roles.map((role) => (
                  <Table.Row key={role}>
                    <Table.Cell className="tt-rt-title">{ROLE_LABEL[role]}</Table.Cell>
                    {view.modules.map((module) => {
                      const lock = view.locked[role]?.[module];
                      const checked = lock ? lock.allowed : draft[role][module];
                      const changed = !lock && draft[role][module] !== view.matrix[role][module];
                      const label = `${ROLE_LABEL[role]}: ${MODULE_LABEL[module]}`;
                      const box = (
                        <span className={`tt-perm-cell${changed ? ' tt-perm-changed' : ''}${lock ? ' tt-perm-locked' : ''}`}>
                          <Checkbox
                            id={`tt-permiso-${role}-${module}`}
                            aria-label={lock ? `${label} (fijo: ${lock.reason})` : label}
                            checked={checked}
                            disabled={!!lock || saving}
                            onChange={(_, d) => toggle(role, module, !!d.checked)}
                          />
                          {lock && <Icon name="lock" className="tt-perm-lock" aria-hidden="true" />}
                        </span>
                      );
                      return (
                        <Table.Cell key={module} textAlign="center" data-label={MODULE_LABEL[module]}>
                          {lock ? <Popup content={lock.reason} trigger={box} position="top center" size="small" /> : box}
                        </Table.Cell>
                      );
                    })}
                  </Table.Row>
                ))}
              </Table.Body>
            </Table>

            <p className="tt-hint tt-perms-note">
              <Icon name="lock" />
              Las casillas con candado son fijas: el Administrador siempre conserva acceso total, los roles de tienda
              nunca gestionan solicitudes y el control de accesos está centralizado: solo el Administrador, el Líder y
              el Back de Accesos administran usuarios.
            </p>

            <div className="tt-form-actions tt-perms-actions">
              <Button primary disabled={saving || changes.length === 0} onClick={() => setConfirming(true)}>
                <Icon name="save" />
                {changes.length === 0
                  ? 'Guardar cambios'
                  : `Guardar ${changes.length} ${changes.length === 1 ? 'cambio' : 'cambios'}`}
              </Button>
              <Button basic disabled={saving || changes.length === 0} onClick={() => setDraft(structuredClone(view.matrix))}>
                Descartar
              </Button>
            </div>
          </>
        )}
      </Segment>

      <Segment className="tt-card" loading={!audit}>
        <Header as="h3" className="tt-card-title">
          <Icon name="history" />
          <Header.Content>
            Historial de cambios
            <Header.Subheader>Quién cambió cada permiso, cuándo y qué cambió</Header.Subheader>
          </Header.Content>
        </Header>
        {audit && audit.items.length === 0 ? (
          <p className="tt-hint">Todavía no se ha cambiado ningún permiso. Rige la matriz inicial.</p>
        ) : (
          <Table compact basic="very" unstackable className="tt-rtable">
            <Table.Header>
              <Table.Row>
                <Table.HeaderCell>Cambio</Table.HeaderCell>
                <Table.HeaderCell>Rol</Table.HeaderCell>
                <Table.HeaderCell>Módulo</Table.HeaderCell>
                <Table.HeaderCell>Quién</Table.HeaderCell>
                <Table.HeaderCell>Cuándo</Table.HeaderCell>
              </Table.Row>
            </Table.Header>
            <Table.Body>
              {audit?.items.map((a) => (
                <Table.Row key={a.id}>
                  <Table.Cell className="tt-rt-title">
                    <span className={`tt-perm-change ${a.allowed_after ? 'tt-perm-on' : 'tt-perm-off'}`}>
                      <Icon name={a.allowed_after ? 'check circle' : 'minus circle'} />
                      {a.allowed_after ? 'Activado' : 'Desactivado'}
                    </span>
                  </Table.Cell>
                  <Table.Cell data-label="Rol">{roleLabel(a.role)}</Table.Cell>
                  <Table.Cell data-label="Módulo">{MODULE_LABEL[a.module] ?? a.module}</Table.Cell>
                  <Table.Cell data-label="Quién">{a.changed_by}</Table.Cell>
                  <Table.Cell data-label="Cuándo">{formatDateTime(a.created_at)}</Table.Cell>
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

      <Modal open={confirming} onClose={() => !saving && setConfirming(false)} size="tiny" closeIcon>
        <Modal.Header>Confirmar cambios de permisos</Modal.Header>
        <Modal.Content>
          <p>Estos cambios aplican de inmediato para todos los usuarios de cada rol y quedan en el historial:</p>
          <ul className="tt-perm-summary">
            {changes.map((c) => (
              <li key={`${c.role}-${c.module}`}>
                <span className={`tt-perm-change ${c.allowed ? 'tt-perm-on' : 'tt-perm-off'}`}>
                  <Icon name={c.allowed ? 'check circle' : 'minus circle'} />
                  {c.allowed ? 'Activar' : 'Desactivar'}
                </span>{' '}
                <strong>{MODULE_LABEL[c.module]}</strong> para {ROLE_LABEL[c.role]}
              </li>
            ))}
          </ul>
        </Modal.Content>
        <Modal.Actions>
          <Button basic onClick={() => setConfirming(false)} disabled={saving}>
            Cancelar
          </Button>
          <Button primary loading={saving} disabled={saving} onClick={() => void save()}>
            Guardar cambios
          </Button>
        </Modal.Actions>
      </Modal>
    </>
  );
}
