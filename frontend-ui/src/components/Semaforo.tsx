import type { Estado, SlaConfig } from '../api/types';
import { useUser } from '../auth/AuthContext';
import { formatDuration } from '../lib/format';
import { LUZ_LABEL, SLA_DEFAULT, luzDe, minutosDesde } from '../lib/semaforo';

interface Props {
  /** Fecha de radicación. */
  createdAt: string;
  /** Estado de la solicitud: una gestionada ya no lleva semáforo. */
  estado?: Estado;
  now?: number;
  /** Umbrales; sin ellos, los del perfil del usuario. */
  sla?: SlaConfig;
}

/**
 * Semáforo de antigüedad desde la radicación: verde, ámbar o rojo según los
 * umbrales configurados. Muestra también el tiempo, para no depender solo del color.
 */
export default function Semaforo({ createdAt, estado, now, sla }: Props) {
  const user = useUser();
  if (estado === 'GESTIONADO') return null;
  const cfg = sla ?? user.semaforo ?? SLA_DEFAULT;
  const min = minutosDesde(createdAt, now);
  const luz = luzDe(min, cfg);
  return (
    <span className={`tt-semaforo tt-semaforo-${luz}`} title={`${LUZ_LABEL[luz]} · ${min} min desde la radicación`}>
      <span className="tt-semaforo-dot" aria-hidden="true" />
      {formatDuration(min * 60)}
      <span className="tt-visually-hidden"> · {LUZ_LABEL[luz]}</span>
    </span>
  );
}
