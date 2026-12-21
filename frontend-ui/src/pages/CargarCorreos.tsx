import { useState } from 'react';
import { Button, Form, Icon, Message, Modal, Table } from 'semantic-ui-react';
import { errorMessage, post } from '../api/client';

/** Máximo de filas por carga; el servidor aplica el mismo límite. */
const MAX_ROWS = 3000;

interface Row {
  username: string;
  email: string;
}

interface Issue extends Row {
  row: number;
  status: string;
  message: string;
}

interface ImportResult {
  dry_run: boolean;
  total: number;
  applied: number;
  counts: Record<string, number>;
  issues: Issue[];
}

// Cómo se resume cada resultado. "ok" depende de si es la revisión o la carga.
const STATUS_LABEL: Record<string, string> = {
  unchanged: 'Ya tenían ese mismo correo',
  has_other: 'Ya tienen otro correo (no se cambia)',
  not_found: 'Cédula sin usuario',
  invalid_username: 'Cédula inválida',
  invalid_email: 'Correo inválido',
  email_taken: 'El correo ya es de otro usuario',
  duplicate_email: 'Correo repetido para varias cédulas',
  duplicate_username: 'Cédula repetida con correos distintos',
  repeated_row: 'Filas repetidas',
};

/**
 * Convierte lo pegado en filas de cédula y correo. Acepta las dos columnas
 * copiadas de Excel (separadas por tabulador) o separadas por punto y coma,
 * coma o espacios. Se salta la fila de títulos y las líneas vacías.
 */
export function parseRows(text: string): Row[] {
  const rows: Row[] = [];
  for (const line of text.split(/\r?\n/)) {
    const cells = line.split(/[\t;,]|\s+/).map((c) => c.trim()).filter(Boolean);
    if (cells.length === 0) continue;
    const email = cells.find((c) => c.includes('@')) ?? '';
    // La cédula es la celda con números; si no hay, la primera que no es el correo.
    const username = cells.find((c) => c !== email && /\d/.test(c)) ?? cells.find((c) => c !== email) ?? '';
    // Fila de títulos ("Cédula", "Correo"): no trae números ni correo.
    if (!/\d/.test(username) && !email) continue;
    rows.push({ username, email });
  }
  return rows;
}

interface Props {
  open: boolean;
  onClose: () => void;
  /** Se llama después de una carga para volver a pedir el listado. */
  onDone: () => void;
}

/**
 * Carga de correos en bloque: completa el correo de los usuarios que no lo
 * tienen. Primero revisa (sin guardar) y muestra qué va a pasar; después carga.
 */
export default function CargarCorreos({ open, onClose, onDone }: Props) {
  const [text, setText] = useState('');
  const [review, setReview] = useState<ImportResult | null>(null);
  const [done, setDone] = useState<ImportResult | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const rows = parseRows(text);
  const tooMany = rows.length > MAX_ROWS;

  const reset = () => {
    setText('');
    setReview(null);
    setDone(null);
    setError(null);
  };
  const close = () => {
    if (busy) return;
    reset();
    onClose();
  };

  const send = async (dryRun: boolean) => {
    setBusy(true);
    setError(null);
    try {
      const r = await post<ImportResult>('/api/users/emails', { rows, dry_run: dryRun });
      if (dryRun) {
        setReview(r);
      } else {
        setReview(null);
        setDone(r);
        onDone();
      }
    } catch (e) {
      setError(errorMessage(e));
    } finally {
      setBusy(false);
    }
  };

  const result = done ?? review;
  const summary = result
    ? Object.entries(result.counts)
        .filter(([status]) => status !== 'ok')
        .sort((a, b) => b[1] - a[1])
    : [];

  return (
    <Modal open={open} onClose={close} size="small" closeIcon>
      <Modal.Header>Cargar correos</Modal.Header>
      <Modal.Content>
        {!result && (
          <Form>
            <p className="tt-hint tt-hint-top">
              Copia de Excel las columnas <b>Cédula</b> y <b>Correo</b> y pégalas aquí, una persona por línea. Solo se
              completa el correo de quien no lo tiene: los correos que ya existen no se cambian.
            </p>
            <Form.TextArea
              id="tt-cargar-correos-texto"
              label="Cédula y correo"
              placeholder={'1012345678\tnombre@correo.com'}
              rows={10}
              value={text}
              onChange={(_, d) => setText(String(d.value ?? ''))}
              spellCheck={false}
            />
            <p className="tt-hint">
              {rows.length === 0
                ? 'Todavía no hay filas.'
                : `${rows.length.toLocaleString('es-CO')} ${rows.length === 1 ? 'fila leída' : 'filas leídas'}.`}
              {tooMany && ` Carga como máximo ${MAX_ROWS.toLocaleString('es-CO')} filas a la vez.`}
            </p>
          </Form>
        )}

        {result && (
          <>
            {done ? (
              <Message positive>
                <Icon name="check circle" />
                {done.applied === 1
                  ? 'Se cargó 1 correo.'
                  : `Se cargaron ${done.applied.toLocaleString('es-CO')} correos.`}
              </Message>
            ) : (
              <Message info>
                {result.applied === 0
                  ? 'No hay correos para cargar.'
                  : `Se van a cargar ${result.applied.toLocaleString('es-CO')} de ${result.total.toLocaleString('es-CO')} filas.`}{' '}
                Revisa y confirma.
              </Message>
            )}
            {summary.length > 0 && (
              <>
                <p className="tt-hint tt-hint-top">Estas filas no se cargan:</p>
                <Table compact unstackable size="small">
                  <Table.Body>
                    {summary.map(([status, n]) => (
                      <Table.Row key={status}>
                        <Table.Cell>{STATUS_LABEL[status] ?? status}</Table.Cell>
                        <Table.Cell collapsing textAlign="right">
                          {n.toLocaleString('es-CO')}
                        </Table.Cell>
                      </Table.Row>
                    ))}
                  </Table.Body>
                </Table>
                <div className="tt-cargar-correos-detalle">
                  <Table compact unstackable size="small" celled>
                    <Table.Header>
                      <Table.Row>
                        <Table.HeaderCell collapsing>Fila</Table.HeaderCell>
                        <Table.HeaderCell>Cédula</Table.HeaderCell>
                        <Table.HeaderCell>Correo</Table.HeaderCell>
                        <Table.HeaderCell>Motivo</Table.HeaderCell>
                      </Table.Row>
                    </Table.Header>
                    <Table.Body>
                      {result.issues.map((i) => (
                        <Table.Row key={i.row}>
                          <Table.Cell collapsing>{i.row}</Table.Cell>
                          <Table.Cell>{i.username}</Table.Cell>
                          <Table.Cell>{i.email}</Table.Cell>
                          <Table.Cell>{i.message}</Table.Cell>
                        </Table.Row>
                      ))}
                    </Table.Body>
                  </Table>
                </div>
              </>
            )}
          </>
        )}
        {error && <Message negative content={error} />}
      </Modal.Content>
      <Modal.Actions>
        {!result && (
          <>
            <Button basic onClick={close} disabled={busy}>
              Cancelar
            </Button>
            <Button primary onClick={() => void send(true)} loading={busy} disabled={busy || rows.length === 0 || tooMany}>
              Revisar
            </Button>
          </>
        )}
        {review && !done && (
          <>
            <Button basic onClick={() => setReview(null)} disabled={busy}>
              Volver
            </Button>
            <Button
              primary
              onClick={() => void send(false)}
              loading={busy}
              disabled={busy || review.applied === 0}
            >
              {review.applied === 1 ? 'Cargar 1 correo' : `Cargar ${review.applied.toLocaleString('es-CO')} correos`}
            </Button>
          </>
        )}
        {done && (
          <Button primary onClick={close}>
            Listo
          </Button>
        )}
      </Modal.Actions>
    </Modal>
  );
}
