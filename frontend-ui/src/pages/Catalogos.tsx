import { useCallback, useEffect, useState, type FormEvent } from 'react';
import { Button, Checkbox, Form, Header, Icon, Menu, Message, Modal, Segment, Table } from 'semantic-ui-react';
import { ApiError, errorMessage, get, patch, post } from '../api/client';
import type { CatalogItem, CatalogType } from '../api/types';
import { useUser } from '../auth/AuthContext';
import PageHeader from '../components/PageHeader';
import { collapseSpaces } from '../lib/validation';

const TYPES: { type: CatalogType; label: string; help: string }[] = [
  { type: 'REGIONAL', label: 'Regionales', help: 'Regionales de la operación.' },
  { type: 'TIENDA', label: 'Tiendas', help: 'Cada tienda pertenece a una regional.' },
  { type: 'OPERACION', label: 'Operaciones', help: 'Operación a la que pertenece el servicio.' },
  { type: 'PRODUCTO', label: 'Productos', help: 'Producto que el cliente quiere cancelar.' },
  { type: 'TIPO_DOCUMENTO', label: 'Tipos de documento', help: 'Cada tipo puede tener su regla de formato.' },
  { type: 'RESULTADO_GESTION', label: 'Resultados de gestión', help: 'Cada resultado cierra la solicitud o la deja por retomar.' },
  { type: 'MOTIVO_CANCELACION', label: 'Motivos de cancelación', help: 'Motivos para tipificar la gestión.' },
  {
    type: 'MOTIVO_ESCALAMIENTO',
    label: 'Motivos de escalamiento',
    help: 'Por qué la tienda escala la solicitud al Call Center. «Otro motivo» es el que pide escribir cuál.',
  },
  {
    type: 'ENTIDAD',
    label: 'Entidades de Call Center',
    help: 'Empresa a la que pertenece cada Asesor Call y Supervisor Call. Un aliado solo ve lo suyo; la entidad general ve a todas.',
  },
];

const ESTADO_OPTIONS = [
  { key: 'GESTIONADO', value: 'GESTIONADO', text: 'Cierra la gestión (Gestionado)' },
  { key: 'RETOMAR', value: 'RETOMAR', text: 'Deja la solicitud por retomar' },
];

interface Draft {
  label: string;
  parent_id: number | null;
  validation_pattern: string;
  estado_resultante: string;
  sort_order: string;
  /** Solo ENTIDAD: la entidad ve a todas las demás. */
  alcance_general: boolean;
}

const emptyDraft: Draft = {
  label: '',
  parent_id: null,
  validation_pattern: '',
  estado_resultante: 'GESTIONADO',
  sort_order: '',
  alcance_general: false,
};

export default function Catalogos() {
  const user = useUser();
  const [type, setType] = useState<CatalogType>('REGIONAL');
  const [items, setItems] = useState<CatalogItem[] | null>(null);
  const [regionales, setRegionales] = useState<CatalogItem[]>([]);
  const [error, setError] = useState<string | null>(null);
  const [success, setSuccess] = useState<string | null>(null);
  const [draft, setDraft] = useState<Draft>(emptyDraft);
  const [fields, setFields] = useState<Record<string, string>>({});
  const [saving, setSaving] = useState(false);
  const [busyId, setBusyId] = useState<number | null>(null);
  const [editing, setEditing] = useState<CatalogItem | null>(null);
  const [editDraft, setEditDraft] = useState<Draft>(emptyDraft);
  const [editFields, setEditFields] = useState<Record<string, string>>({});

  const meta = TYPES.find((t) => t.type === type)!;
  // Las entidades de Call Center las crea y las edita solo el Administrador.
  // Los demás las consultan. El servidor exige lo mismo.
  const readOnly = type === 'ENTIDAD' && user.role !== 'ADMINISTRADOR';

  const load = useCallback(() => {
    get<{ items: CatalogItem[] }>(`/api/catalogs/items?type=${type}`)
      .then((r) => {
        setItems(r.items);
        setError(null);
      })
      .catch((e) => setError(errorMessage(e)));
  }, [type]);

  const loadRegionales = useCallback(() => {
    get<{ items: CatalogItem[] }>('/api/catalogs/items?type=REGIONAL')
      .then((r) => setRegionales(r.items.filter((i) => i.is_active)))
      .catch(() => undefined);
  }, []);

  useEffect(() => {
    setItems(null);
    setDraft(emptyDraft);
    setFields({});
    setSuccess(null);
    load();
    if (type === 'TIENDA') loadRegionales();
  }, [type, load, loadRegionales]);

  const payload = (d: Draft) => ({
    label: d.label,
    ...(type === 'TIENDA' ? { parent_id: d.parent_id } : {}),
    ...(type === 'TIPO_DOCUMENTO' ? { validation_pattern: d.validation_pattern } : {}),
    ...(type === 'RESULTADO_GESTION' ? { estado_resultante: d.estado_resultante } : {}),
    ...(type === 'ENTIDAD' ? { alcance_general: d.alcance_general } : {}),
    ...(d.sort_order.trim() !== '' ? { sort_order: Number(d.sort_order) } : {}),
  });

  const add = async (e: FormEvent) => {
    e.preventDefault();
    if (saving || !collapseSpaces(draft.label)) return;
    setSaving(true);
    setFields({});
    setError(null);
    setSuccess(null);
    try {
      const res = await post<{ item: CatalogItem }>('/api/catalogs/items', { catalog_type: type, ...payload(draft) });
      setSuccess(
        type === 'ENTIDAD'
          ? `"${res.item.label}" quedó disponible de inmediato para asignarla en Usuarios.`
          : `"${res.item.label}" quedó disponible de inmediato en el formulario.`,
      );
      setDraft(emptyDraft);
      load();
    } catch (err) {
      if (err instanceof ApiError && Object.keys(err.fields).length > 0) setFields(err.fields);
      else setError(errorMessage(err));
    } finally {
      setSaving(false);
    }
  };

  const toggle = async (it: CatalogItem) => {
    setBusyId(it.id);
    setSuccess(null);
    try {
      await patch(`/api/catalogs/items/${it.id}`, { is_active: !it.is_active });
      load();
    } catch (e) {
      // Por ejemplo, una entidad con usuarios activos no se puede desactivar.
      setError(e instanceof ApiError && e.fields.is_active ? e.fields.is_active : errorMessage(e));
    } finally {
      setBusyId(null);
    }
  };

  const startEdit = (it: CatalogItem) => {
    setEditing(it);
    setEditFields({});
    setEditDraft({
      label: it.label,
      parent_id: it.parent_id,
      validation_pattern: it.validation_pattern ?? '',
      estado_resultante: it.estado_resultante ?? 'GESTIONADO',
      sort_order: String(it.sort_order),
      alcance_general: it.alcance_general,
    });
  };

  const saveEdit = async (e: FormEvent) => {
    e.preventDefault();
    if (!editing || saving) return;
    setSaving(true);
    setEditFields({});
    try {
      await patch(`/api/catalogs/items/${editing.id}`, payload(editDraft));
      setEditing(null);
      load();
    } catch (err) {
      if (err instanceof ApiError && Object.keys(err.fields).length > 0) setEditFields(err.fields);
      else setEditFields({ label: errorMessage(err) });
    } finally {
      setSaving(false);
    }
  };

  const extraFields = (prefix: string, d: Draft, set: (d: Draft) => void, errs: Record<string, string>) => (
    <>
      {type === 'TIENDA' && (
        <Form.Select
              id={`${prefix}-regional`}
          required
          label="Regional"
          placeholder="Selecciona"
          options={regionales.map((r) => ({ key: r.id, value: r.id, text: r.label }))}
          value={d.parent_id ?? ''}
          onChange={(_, v) => set({ ...d, parent_id: Number(v.value) })}
          error={errs.parent_id || undefined}
        />
      )}
      {type === 'TIPO_DOCUMENTO' && (
        <Form.Input
              id={`${prefix}-regla`}
          label="Regla de formato (expresión regular, opcional)"
          placeholder="^[0-9]{6,10}$"
          value={d.validation_pattern}
          onChange={(_, v) => set({ ...d, validation_pattern: v.value })}
          error={errs.validation_pattern || undefined}
        />
      )}
      {type === 'RESULTADO_GESTION' && (
        <Form.Select
              id={`${prefix}-efecto`}
          required
          label="Al registrar este resultado"
          options={ESTADO_OPTIONS}
          value={d.estado_resultante}
          onChange={(_, v) => set({ ...d, estado_resultante: String(v.value) })}
          error={errs.estado_resultante || undefined}
        />
      )}
      {type === 'ENTIDAD' && (
        <Form.Field className="tt-cat-alcance">
          <Checkbox
            id={`${prefix}-alcance-general`}
            label="Entidad general: ve a todas las entidades"
            checked={d.alcance_general}
            onChange={(_, v) => set({ ...d, alcance_general: Boolean(v.checked) })}
          />
        </Form.Field>
      )}
    </>
  );

  const extraCell = (it: CatalogItem) => {
    if (type === 'TIENDA') return regionales.find((r) => r.id === it.parent_id)?.label ?? '—';
    if (type === 'TIPO_DOCUMENTO') return it.validation_pattern ? <code>{it.validation_pattern}</code> : 'Regla básica';
    if (type === 'RESULTADO_GESTION') return it.estado_resultante === 'RETOMAR' ? 'Deja por retomar' : 'Cierra la gestión';
    if (type === 'ENTIDAD') return it.alcance_general ? 'General: ve a todas' : 'Aliado: solo ve lo suyo';
    return null;
  };
  const extraHeader =
    type === 'TIENDA'
      ? 'Regional'
      : type === 'TIPO_DOCUMENTO'
        ? 'Regla'
        : type === 'RESULTADO_GESTION'
          ? 'Efecto'
          : type === 'ENTIDAD'
            ? 'Alcance'
            : null;

  return (
    <div className="tt-page">
      <PageHeader
        icon="list alternate outline"
        title="Catálogos"
        subtitle="Los cambios se guardan en la base de datos y aplican de inmediato, sin tocar código."
      />

      <div className="tt-catalogs">
        <Menu vertical className="tt-catalog-menu" aria-label="Tipo de catálogo">
          {TYPES.map((t) => (
            <Menu.Item key={t.type} active={t.type === type} onClick={() => setType(t.type)}>
              {t.label}
            </Menu.Item>
          ))}
        </Menu>

        <div className="tt-catalog-body">
          {error && <Message negative content={error} onDismiss={() => setError(null)} />}
          {success && <Message positive className="tt-success" content={success} onDismiss={() => setSuccess(null)} />}

          {readOnly && (
            <Message info size="small" className="tt-readonly">
              <Icon name="lock" />
              Las entidades de Call Center las crea y las edita solo el Administrador. Aquí puedes consultarlas.
            </Message>
          )}
          {!readOnly && (
          <Segment className="tt-card">
            <Header as="h3" className="tt-card-title">
              <Icon name="plus" />
              <Header.Content>
                Agregar a {meta.label.toLowerCase()}
                <Header.Subheader>{meta.help}</Header.Subheader>
              </Header.Content>
            </Header>
            <Form onSubmit={add}>
              <Form.Group widths="equal">
                <Form.Input
              id="tt-catalogos-nombre"
                  required
                  label="Nombre"
                  placeholder="Nombre del nuevo valor"
                  maxLength={80}
                  value={draft.label}
                  onChange={(_, d) => setDraft({ ...draft, label: d.value })}
                  error={fields.label || undefined}
                />
                {extraFields('tt-cat-add', draft, setDraft, fields)}
              </Form.Group>
              <Button primary type="submit" loading={saving && !editing} disabled={saving || !collapseSpaces(draft.label)}>
                Agregar
              </Button>
            </Form>
          </Segment>
          )}

          <Segment className="tt-card" loading={!items}>
            <Table compact basic="very" unstackable className="tt-rtable">
              <Table.Header>
                <Table.Row>
                  <Table.HeaderCell>Nombre</Table.HeaderCell>
                  <Table.HeaderCell>Código</Table.HeaderCell>
                  {extraHeader && <Table.HeaderCell>{extraHeader}</Table.HeaderCell>}
                  <Table.HeaderCell textAlign="right">Orden</Table.HeaderCell>
                  <Table.HeaderCell>Activo</Table.HeaderCell>
                  <Table.HeaderCell />
                </Table.Row>
              </Table.Header>
              <Table.Body>
                {items?.map((it) => (
                  <Table.Row key={it.id} className={it.is_active ? '' : 'tt-row-inactive'}>
                    <Table.Cell className="tt-rt-title">{it.label}</Table.Cell>
                    <Table.Cell data-label="Código">
                      <code>{it.code}</code>
                    </Table.Cell>
                    {extraHeader && <Table.Cell data-label={extraHeader}>{extraCell(it)}</Table.Cell>}
                    <Table.Cell textAlign="right" data-label="Orden">{it.sort_order}</Table.Cell>
                    <Table.Cell data-label="Activo">
                      <Checkbox
                        toggle
                        checked={it.is_active}
                        disabled={busyId === it.id || readOnly}
                        aria-label={`${it.label} activo`}
                        onChange={() => void toggle(it)}
                      />
                    </Table.Cell>
                    <Table.Cell collapsing textAlign="right" className="tt-rt-actions">
                      {!readOnly && (
                        <Button size="tiny" basic onClick={() => startEdit(it)}>
                          Editar
                        </Button>
                      )}
                    </Table.Cell>
                  </Table.Row>
                ))}
              </Table.Body>
            </Table>
            <p className="tt-hint">
              {type === 'ENTIDAD'
                ? 'Una entidad con usuarios activos no se puede desactivar: primero pásalos a otra entidad en Usuarios.'
                : 'Desactivar un valor lo quita de los formularios sin borrar las solicitudes que ya lo usan.'}
            </p>
          </Segment>
        </div>
      </div>

      <Modal open={!!editing} onClose={() => !saving && setEditing(null)} size="tiny" closeIcon>
        <Modal.Header>Editar valor</Modal.Header>
        <Modal.Content>
          <Form id="tt-catalog-edit" onSubmit={saveEdit}>
            <Form.Input
              id="tt-catalogos-nombre-2"
              required
              label="Nombre"
              maxLength={80}
              value={editDraft.label}
              onChange={(_, d) => setEditDraft({ ...editDraft, label: d.value })}
              error={editFields.label || undefined}
            />
            {extraFields('tt-cat-edit', editDraft, setEditDraft, editFields)}
            <Form.Input
              id="tt-catalogos-orden"
              label="Orden"
              type="number"
              value={editDraft.sort_order}
              onChange={(_, d) => setEditDraft({ ...editDraft, sort_order: d.value })}
            />
            <p className="tt-hint">El código ({editing?.code}) no cambia al renombrar.</p>
          </Form>
        </Modal.Content>
        <Modal.Actions>
          <Button basic onClick={() => setEditing(null)} disabled={saving}>
            Cancelar
          </Button>
          <Button primary type="submit" form="tt-catalog-edit" loading={saving} disabled={saving || !collapseSpaces(editDraft.label)}>
            Guardar
          </Button>
        </Modal.Actions>
      </Modal>
    </div>
  );
}
