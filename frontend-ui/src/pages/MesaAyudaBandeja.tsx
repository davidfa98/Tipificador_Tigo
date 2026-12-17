import { useCallback, useEffect, useRef, useState, type FormEvent } from 'react';
import { Button, Confirm, Form, Header, Icon, Label, Message, Modal, Pagination, Segment, Table } from 'semantic-ui-react';
import { ApiError, errorMessage, get, post } from '../api/client';
import type { HelpDeskAccount, HelpDeskCase, HelpDeskEstado, HelpDeskNotice, HelpDeskTray } from '../api/types';
import { useUser } from '../auth/AuthContext';
import { CallLink, Field } from '../components/SolicitudCard';
import { ROLE_LABEL, ago, entidadLabel, formatDateTime } from '../lib/format';

type Filtro = 'abiertos' | 'cerrados';
type Accion = 'contrasena' | 'verificacion';

const ESTADO: Record<HelpDeskEstado, { label: string; className: string; icon: 'clock outline' | 'headphones' | 'check' | 'ban' }> = {
  ABIERTO: { label: 'Abierto', className: 'tt-estado-pendiente', icon: 'clock outline' },
  EN_PROCESO: { label: 'En proceso', className: 'tt-estado-en_gestion', icon: 'headphones' },
  RESUELTO: { label: 'Resuelto', className: 'tt-estado-gestionado', icon: 'check' },
  DESCARTADO: { label: 'Descartado', className: '', icon: 'ban' },
};

// El ANS de desbloqueos, contraseñas y reinicios es de 2 horas hábiles: pasado
// ese tiempo el caso se marca para atenderlo primero.
const ANS_MS = 2 * 60 * 60 * 1000;

const NOTA_ACCION: Record<Accion, string> = {
  contrasena: 'Contraseña restablecida y entregada a la persona por llamada.',
  verificacion: 'Verificación en dos pasos reiniciada: se configura de nuevo al ingresar.',
};

const abierto = (c: HelpDeskCase) => c.estado === 'ABIERTO' || c.estado === 'EN_PROCESO';

/** Número de caso que la persona recibe por correo: MA-000123. */
const numeroCaso = (id: number) => `MA-${String(id).padStart(6, '0')}`;

const AVISO_TIPO: Record<HelpDeskNotice['tipo'], string> = {
  RECIBIDO: 'Aviso de recibido',
  CERRADO: 'Aviso de cierre',
};

/** Cómo va cada correo que se le envía a la persona por su caso. */
function AvisosCorreo({ avisos, activo }: { avisos: HelpDeskNotice[]; activo: boolean }) {
  if (avisos.length === 0) return null;
  return (
    <ul className="tt-ayuda-avisos" aria-label="Avisos por correo">
      {avisos.map((a) => (
        <li key={a.tipo}>
          <span className="tt-ayuda-aviso-tipo">{AVISO_TIPO[a.tipo]}</span>
          {a.estado === 'ENVIADO' ? (
            <>
              <Label size="mini" className="tt-estado tt-estado-gestionado">
                <Icon name="check" />
                Enviado
              </Label>
              <span className="tt-sub">{formatDateTime(a.enviado_at)}</span>
            </>
          ) : a.estado === 'PENDIENTE' ? (
            <>
              <Label size="mini" className="tt-estado tt-estado-pendiente">
                <Icon name="clock outline" />
                {activo ? 'Enviando' : 'En espera'}
              </Label>
              {!activo && <span className="tt-sub">Sale cuando se active el envío de correos.</span>}
              {activo && a.error && <span className="tt-sub">Se reintenta: {a.error}</span>}
            </>
          ) : (
            <>
              <Label size="mini" className="tt-estado">
                <Icon name={a.estado === 'FALLIDO' ? 'warning circle' : 'ban'} />
                {a.estado === 'FALLIDO' ? 'No se pudo enviar' : 'No se envió'}
              </Label>
              {a.error && <span className="tt-sub">{a.error}</span>}
            </>
          )}
        </li>
      ))}
    </ul>
  );
}

function EstadoCaso({ estado }: { estado: HelpDeskEstado }) {
  const e = ESTADO[estado];
  return (
    <Label size="small" className={`tt-estado ${e.className}`}>
      <Icon name={e.icon} />
      {e.label}
    </Label>
  );
}

/** Resumen de la cuenta de la cédula, para la tabla. */
function CuentaResumen({ cuenta }: { cuenta: HelpDeskAccount | null }) {
  if (!cuenta) return <span className="tt-sub">Sin cuenta con esa cédula</span>;
  if (!cuenta.administrable) {
    return (
      <>
        {ROLE_LABEL[cuenta.role] ?? cuenta.role}
        <div className="tt-sub">No la administras</div>
      </>
    );
  }
  return (
    <>
      {ROLE_LABEL[cuenta.role] ?? cuenta.role}
      <div>
        {!cuenta.is_active && <Label size="mini">Inactiva</Label>}
        {cuenta.locked && (
          <Label size="mini" className="tt-estado tt-estado-pendiente">
            Bloqueada
          </Label>
        )}
      </div>
    </>
  );
}

/**
 * Bandeja de la mesa de ayuda: los casos que llegan desde la pantalla de
 * ingreso. Se consulta al abrirla y con el botón Actualizar, no sola.
 */
export default function MesaAyudaBandeja() {
  const me = useUser();
  const [filtro, setFiltro] = useState<Filtro>('abiertos');
  const [page, setPage] = useState(1);
  const [data, setData] = useState<HelpDeskTray | null>(null);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const requestSeq = useRef(0);

  const [caso, setCaso] = useState<HelpDeskCase | null>(null);
  const [busy, setBusy] = useState<string | null>(null);
  const [caseError, setCaseError] = useState<string | null>(null);
  const [confirm, setConfirm] = useState<Accion | null>(null);
  const [temporal, setTemporal] = useState<{ username: string; password: string } | null>(null);
  const [copied, setCopied] = useState(false);
  const [resultado, setResultado] = useState<'RESUELTO' | 'DESCARTADO'>('RESUELTO');
  const [nota, setNota] = useState('');
  const [notaEditada, setNotaEditada] = useState(false);
  const [hechas, setHechas] = useState<Accion[]>([]);
  const [fields, setFields] = useState<Record<string, string>>({});

  const load = useCallback(() => {
    const seq = ++requestSeq.current;
    setLoading(true);
    get<HelpDeskTray>(`/api/mesa-ayuda/bandeja?estado=${filtro}&page=${page}`)
      .then((r) => {
        if (seq !== requestSeq.current) return;
        const lastPage = Math.max(1, Math.ceil(r.total / r.page_size));
        if (r.page > lastPage) {
          setPage(lastPage);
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
  }, [filtro, page]);
  useEffect(load, [load]);

  const cambiarFiltro = (f: Filtro) => {
    setFiltro(f);
    setPage(1);
  };

  const abrir = (c: HelpDeskCase) => {
    setCaso(c);
    setCaseError(null);
    setTemporal(null);
    setResultado('RESUELTO');
    setNota('');
    setNotaEditada(false);
    setHechas([]);
    setFields({});
  };

  const cerrarVentana = () => {
    if (busy) return;
    setCaso(null);
    setTemporal(null);
  };

  /** Llama a una acción del caso y deja en pantalla el caso actualizado. */
  const accion = async <T extends { caso: HelpDeskCase }>(nombre: string, path: string, body?: unknown) => {
    if (!caso) return null;
    setBusy(nombre);
    setCaseError(null);
    try {
      const res = await post<T>(`/api/mesa-ayuda/bandeja/${caso.id}/${path}`, body);
      setCaso(res.caso);
      load();
      return res;
    } catch (e) {
      if (e instanceof ApiError && Object.keys(e.fields).length > 0) setFields(e.fields);
      else setCaseError(errorMessage(e));
      return null;
    } finally {
      setBusy(null);
    }
  };

  const hecha = (a: Accion) => {
    const todas = hechas.includes(a) ? hechas : [...hechas, a];
    setHechas(todas);
    if (!notaEditada) setNota(todas.map((x) => NOTA_ACCION[x]).join(' '));
  };

  const restablecer = async () => {
    setConfirm(null);
    const res = await accion<{ caso: HelpDeskCase; username: string; temporary_password: string }>(
      'contrasena',
      'restablecer-contrasena',
    );
    if (res) {
      setCopied(false);
      setTemporal({ username: res.username, password: res.temporary_password });
      hecha('contrasena');
    }
  };

  const reiniciar = async () => {
    setConfirm(null);
    if (await accion('verificacion', 'reiniciar-verificacion')) hecha('verificacion');
  };

  const cerrarCaso = async (e: FormEvent) => {
    e.preventDefault();
    setFields({});
    const res = await accion('cerrar', 'cerrar', { resultado, nota });
    if (res) setTemporal(null);
  };

  const copy = async () => {
    if (!temporal) return;
    try {
      await navigator.clipboard.writeText(temporal.password);
      setCopied(true);
    } catch {
      setCopied(false);
    }
  };

  const casos = data?.casos ?? null;
  const total = data?.total ?? 0;
  const totalPages = Math.max(1, Math.ceil(total / (data?.page_size ?? 20)));
  const now = Date.now();
  const cuenta = caso?.cuenta ?? null;
  const esPropia = caso != null && caso.cedula === me.username;
  const tomadoPorOtro = caso?.estado === 'EN_PROCESO' && caso.atendido_por_id != null && caso.atendido_por_id !== me.id;

  return (
    <>
      {error && <Message negative content={error} onDismiss={() => setError(null)} />}
      {data && !data.correo_activo && (
        <Message info size="small" icon>
          <Icon name="mail outline" />
          <Message.Content>
            Los avisos por correo aún no están activos. Los casos llegan igual y sus avisos quedan en espera hasta 24
            horas: salen en cuanto se configure el envío.
          </Message.Content>
        </Message>
      )}
      <Segment className="tt-card" loading={!data && !error}>
        <div className="tt-users-tools tt-ayuda-tools">
          <div className="tt-segmented tt-segmented-light" role="tablist" aria-label="Casos de la mesa de ayuda">
            {(['abiertos', 'cerrados'] as const).map((f) => (
              <button
                key={f}
                type="button"
                role="tab"
                aria-selected={filtro === f}
                className={`tt-segmented-item${filtro === f ? ' active' : ''}`}
                onClick={() => cambiarFiltro(f)}
              >
                {f === 'abiertos' ? `Abiertos${data ? ` (${data.abiertos})` : ''}` : 'Cerrados'}
              </button>
            ))}
          </div>
          <Button basic onClick={load} loading={loading && !!data} disabled={loading}>
            <Icon name="refresh" />
            Actualizar
          </Button>
        </div>
        <p className="tt-hint">
          {filtro === 'abiertos'
            ? 'Del más antiguo al más reciente. Contraseñas, desbloqueos y reinicios tienen un ANS de 2 horas hábiles.'
            : 'Los últimos casos cerrados primero.'}
        </p>

        {casos && casos.length === 0 ? (
          <div className="tt-empty">
            <Icon name={filtro === 'abiertos' ? 'check circle outline' : 'inbox'} size="big" />
            <p>
              {filtro === 'abiertos'
                ? 'No hay casos abiertos. Cuando alguien pida ayuda desde la pantalla de ingreso, aparece aquí.'
                : 'Aún no hay casos cerrados.'}
            </p>
          </div>
        ) : (
          <Table compact basic="very" unstackable className="tt-rtable">
            <Table.Header>
              <Table.Row>
                <Table.HeaderCell>Persona</Table.HeaderCell>
                <Table.HeaderCell>Motivo</Table.HeaderCell>
                <Table.HeaderCell>Recibido</Table.HeaderCell>
                <Table.HeaderCell>Cuenta</Table.HeaderCell>
                <Table.HeaderCell>Estado</Table.HeaderCell>
                <Table.HeaderCell />
              </Table.Row>
            </Table.Header>
            <Table.Body>
              {casos?.map((c) => {
                const vencido = abierto(c) && now - new Date(c.created_at).getTime() > ANS_MS;
                return (
                  <Table.Row key={c.id}>
                    <Table.Cell className="tt-rt-title">
                      {c.nombre}
                      <div className="tt-sub">
                        {numeroCaso(c.id)} · Cédula {c.cedula}
                      </div>
                    </Table.Cell>
                    <Table.Cell data-label="Motivo">
                      {c.motivo_label}
                      {c.reintentos > 0 && (
                        <div className="tt-sub">
                          Insistió {c.reintentos} {c.reintentos === 1 ? 'vez' : 'veces'}
                        </div>
                      )}
                    </Table.Cell>
                    <Table.Cell data-label="Recibido">
                      {formatDateTime(c.created_at)}
                      <div className="tt-sub">
                        {vencido ? (
                          <Label size="mini" className="tt-estado tt-estado-pendiente">
                            {ago(c.created_at, now)}
                          </Label>
                        ) : (
                          ago(c.created_at, now)
                        )}
                      </div>
                    </Table.Cell>
                    <Table.Cell data-label="Cuenta">
                      <CuentaResumen cuenta={c.cuenta} />
                    </Table.Cell>
                    <Table.Cell data-label="Estado" className="tt-rt-estado">
                      <EstadoCaso estado={c.estado} />
                      {c.atendido_por && (
                        <div className="tt-sub">
                          {abierto(c) ? 'Lo atiende' : 'Cerró'} {c.atendido_por}
                        </div>
                      )}
                    </Table.Cell>
                    <Table.Cell collapsing textAlign="right" className="tt-rt-actions">
                      <Button size="tiny" primary={abierto(c)} basic={!abierto(c)} onClick={() => abrir(c)}>
                        {abierto(c) ? 'Atender' : 'Ver'}
                      </Button>
                    </Table.Cell>
                  </Table.Row>
                );
              })}
            </Table.Body>
          </Table>
        )}
        {totalPages > 1 && (
          <div className="tt-users-pages">
            <Pagination
              className="tt-pagination"
              aria-label="Páginas de casos"
              activePage={page}
              totalPages={totalPages}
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

      <Modal open={!!caso} onClose={cerrarVentana} size="small" closeIcon>
        <Modal.Header>
          Caso {caso ? numeroCaso(caso.id) : ''} · {caso?.motivo_label}
        </Modal.Header>
        {caso && (
          <Modal.Content scrolling>
            <div className="tt-ayuda-estado">
              <EstadoCaso estado={caso.estado} />
              {caso.atendido_por && (
                <span className="tt-sub">
                  {abierto(caso) ? 'Lo atiende' : 'Lo cerró'} {caso.atendido_por}
                  {caso.atendido_at && ` el ${formatDateTime(caso.atendido_at)}`}
                </span>
              )}
            </div>
            <dl className="tt-datos">
              <Field label="Nombre que escribió">{caso.nombre}</Field>
              <Field label="Cédula">{caso.cedula}</Field>
              <Field label="Recibido">
                {formatDateTime(caso.created_at)} ({ago(caso.created_at, now)})
              </Field>
              {caso.reintentos > 0 && (
                <Field label="Volvió a escribir">
                  {caso.reintentos} {caso.reintentos === 1 ? 'vez' : 'veces'}, la última {formatDateTime(caso.ultimo_intento_at)}
                </Field>
              )}
            </dl>
            <div className="tt-contactos">
              <CallLink label="Celular de contacto" phone={caso.telefono} />
            </div>
            <dl className="tt-datos">
              <Field label="Correo registrado">
                {caso.correo ?? 'Sin correo registrado: no le llegan avisos, avísale por llamada'}
              </Field>
            </dl>
            <AvisosCorreo avisos={caso.avisos} activo={!!data?.correo_activo} />
            {caso.detalle && (
              <div className="tt-observacion">
                <div className="tt-field-label">Lo que contó</div>
                {caso.detalle}
              </div>
            )}

            <Header as="h4" className="tt-ayuda-seccion">
              <Icon name="id badge outline" />
              <Header.Content>Cuenta en la plataforma</Header.Content>
            </Header>
            {!cuenta ? (
              <Message info size="small">
                No hay ninguna cuenta con la cédula {caso.cedula}. Si la persona debe tenerla, su jefe la pide con la
                matriz de creación de usuarios.
              </Message>
            ) : esPropia ? (
              <Message info size="small">Es tu propia cuenta: pídele a otra persona que atienda este caso.</Message>
            ) : !cuenta.administrable ? (
              <Message info size="small">
                La cuenta es de un {ROLE_LABEL[cuenta.role] ?? cuenta.role} y no la administras: pásale el caso al
                Administrador.
              </Message>
            ) : (
              <>
                <dl className="tt-datos">
                  <Field label="Nombre en la plataforma">{cuenta.full_name}</Field>
                  <Field label="Rol">{ROLE_LABEL[cuenta.role] ?? cuenta.role}</Field>
                  {cuenta.tienda && (
                    <Field label="Tienda">
                      {cuenta.tienda}
                      {cuenta.regional && ` (${cuenta.regional})`}
                    </Field>
                  )}
                  {(cuenta.role === 'ASESOR_CALL' || cuenta.role === 'SUPERVISOR_CALL') && (
                    <Field label="Operación">{entidadLabel(cuenta.entidad, me.mixto_enabled)}</Field>
                  )}
                  <Field label="Estado">
                    {cuenta.is_active ? 'Activa' : 'Desactivada'}
                    {cuenta.locked && ' · bloqueada por intentos'}
                  </Field>
                  <Field label="Verificación en dos pasos">
                    {cuenta.mfa_enrolled ? 'Configurada' : cuenta.mfa_required ? 'Sin configurar' : 'No se le pide'}
                  </Field>
                  <Field label="Último ingreso">{formatDateTime(cuenta.last_login_at)}</Field>
                </dl>
                {!cuenta.is_active ? (
                  <Message info size="small">
                    La cuenta está desactivada. Si la persona sigue trabajando, su jefe debe pedir que la reactiven.
                  </Message>
                ) : (
                  abierto(caso) && (
                    <>
                      <Message warning size="small" className="tt-ayuda-aviso">
                        <Icon name="shield alternate" />
                        Antes de cambiar algo confirma que es la persona: que el nombre coincida y valídalo con su jefe.
                        Sin esa confirmación no entregues una contraseña temporal.
                      </Message>
                      <div className="tt-detail-actions">
                        <Button
                          basic
                          primary
                          onClick={() => setConfirm('contrasena')}
                          loading={busy === 'contrasena'}
                          disabled={!!busy}
                        >
                          <Icon name="key" />
                          {cuenta.locked ? 'Restablecer contraseña y desbloquear' : 'Restablecer contraseña'}
                        </Button>
                        {cuenta.mfa_enrolled && (
                          <Button
                            basic
                            primary
                            onClick={() => setConfirm('verificacion')}
                            loading={busy === 'verificacion'}
                            disabled={!!busy}
                          >
                            <Icon name="mobile alternate" />
                            Reiniciar verificación en dos pasos
                          </Button>
                        )}
                      </div>
                    </>
                  )
                )}
              </>
            )}

            {temporal && (
              <div className="tt-ayuda-temporal">
                <p>Díctale estos datos a la persona por llamada. La contraseña temporal no se volverá a mostrar.</p>
                <Segment className="tt-credentials">
                  <div>
                    <span className="tt-field-label">Cédula (usuario de ingreso)</span>
                    <code>{temporal.username}</code>
                  </div>
                  <div>
                    <span className="tt-field-label">Contraseña temporal</span>
                    <code>{temporal.password}</code>
                  </div>
                </Segment>
                <Button basic size="small" onClick={() => void copy()}>
                  <Icon name={copied ? 'check' : 'copy outline'} />
                  {copied ? 'Copiada' : 'Copiar contraseña'}
                </Button>
              </div>
            )}

            {caseError && <Message negative size="small" content={caseError} onDismiss={() => setCaseError(null)} />}

            {abierto(caso) ? (
              <Form id="tt-ayuda-cerrar" className="tt-gestion-form" onSubmit={cerrarCaso}>
                <Header as="h4">Cerrar el caso</Header>
                <Form.Group inline>
                  <label htmlFor="tt-ayuda-resuelto">Resultado</label>
                  <Form.Radio
                    id="tt-ayuda-resuelto"
                    label="Resuelto"
                    name="resultado"
                    value="RESUELTO"
                    checked={resultado === 'RESUELTO'}
                    onChange={() => setResultado('RESUELTO')}
                  />
                  <Form.Radio
                    id="tt-ayuda-descartado"
                    label="Descartado"
                    name="resultado"
                    value="DESCARTADO"
                    checked={resultado === 'DESCARTADO'}
                    onChange={() => setResultado('DESCARTADO')}
                  />
                </Form.Group>
                <Form.TextArea
                  id="tt-ayuda-nota"
                  label="Qué se hizo"
                  placeholder={
                    resultado === 'RESUELTO'
                      ? 'Por ejemplo: se restableció la contraseña y se le entregó por llamada.'
                      : 'Por ejemplo: no se pudo confirmar que fuera la persona.'
                  }
                  rows={2}
                  maxLength={500}
                  value={nota}
                  onChange={(_, d) => {
                    setNota(String(d.value ?? ''));
                    setNotaEditada(true);
                  }}
                  error={fields.nota || undefined}
                />
                {caso.correo && (
                  <p className="tt-hint">
                    <Icon name="mail outline" />
                    La persona recibe esta nota por correo. No escribas contraseñas ni datos internos.
                  </p>
                )}
              </Form>
            ) : (
              caso.nota && (
                <div className="tt-observacion">
                  <div className="tt-field-label">Nota de cierre</div>
                  {caso.nota}
                </div>
              )
            )}
          </Modal.Content>
        )}
        <Modal.Actions>
          {caso && abierto(caso) && caso.estado === 'ABIERTO' && (
            <Button basic onClick={() => void accion('atender', 'atender')} loading={busy === 'atender'} disabled={!!busy}>
              <Icon name="hand paper outline" />
              Lo atiendo yo
            </Button>
          )}
          {tomadoPorOtro && <span className="tt-sub tt-ayuda-tomado">Lo está atendiendo {caso?.atendido_por}</span>}
          <Button basic onClick={cerrarVentana} disabled={!!busy}>
            Salir
          </Button>
          {caso && abierto(caso) && (
            <Button
              primary
              type="submit"
              form="tt-ayuda-cerrar"
              loading={busy === 'cerrar'}
              disabled={!!busy || nota.trim().length < 5}
            >
              Cerrar caso
            </Button>
          )}
        </Modal.Actions>
      </Modal>

      <Confirm
        open={confirm != null}
        size="tiny"
        header={confirm === 'verificacion' ? 'Reiniciar verificación en dos pasos' : 'Restablecer contraseña'}
        content={
          confirm === 'verificacion'
            ? `Se borra la verificación de ${cuenta?.full_name ?? ''} y se cierran sus sesiones. En su próximo ingreso la configura de nuevo con su celular.`
            : `Se generará una contraseña temporal para ${cuenta?.full_name ?? ''}, se cerrarán sus sesiones y se quitará cualquier bloqueo.`
        }
        cancelButton="Cancelar"
        confirmButton={confirm === 'verificacion' ? 'Reiniciar' : 'Restablecer'}
        onCancel={() => setConfirm(null)}
        onConfirm={() => void (confirm === 'verificacion' ? reiniciar() : restablecer())}
      />
    </>
  );
}
