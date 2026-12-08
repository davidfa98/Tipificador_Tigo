import { Icon, Label, type SemanticICONS } from 'semantic-ui-react';
import type { Estado } from '../api/types';
import { ESTADO_LABEL } from '../lib/format';

const ICON: Record<Estado, SemanticICONS> = {
  PENDIENTE: 'clock outline',
  EN_GESTION: 'headphones',
  GESTIONADO: 'check',
  RETOMAR: 'redo',
};

/** Etiqueta de estado con el color de la paleta y un ícono (no depende solo del color). */
export default function EstadoLabel({ estado, size }: { estado: Estado; size?: 'mini' | 'tiny' | 'small' | 'medium' }) {
  return (
    <Label className={`tt-estado tt-estado-${estado.toLowerCase()}`} size={size ?? 'small'}>
      <Icon name={ICON[estado]} />
      {ESTADO_LABEL[estado]}
    </Label>
  );
}
