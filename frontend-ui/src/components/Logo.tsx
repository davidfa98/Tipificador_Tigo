import { useState } from 'react';
import { APP_NAME, useLogoUrl } from '../branding';

interface Props {
  /** Alto en píxeles; el ancho se ajusta solo para no deformar ni romper el layout. */
  height: number;
  /** Versión en blanco para fondos azules. */
  inverted?: boolean;
}

export default function Logo({ height, inverted }: Props) {
  const url = useLogoUrl();
  const [failed, setFailed] = useState(false);

  if (failed) {
    return (
      <span className={`tt-logo-fallback${inverted ? ' inverted' : ''}`} style={{ fontSize: height * 0.7 }}>
        tigo
      </span>
    );
  }
  return (
    <img
      src={url}
      alt={APP_NAME}
      height={height}
      className={`tt-logo${inverted ? ' inverted' : ''}`}
      style={{ height, width: 'auto' }}
      onError={() => setFailed(true)}
    />
  );
}
