import { useEffect, type ReactNode } from 'react';
import { Link } from 'react-router-dom';
import { APP_NAME } from '../branding';
import Logo from '../components/Logo';
import { LEGAL, LEGAL_COMPLETO, LEGAL_PATHS, LEGAL_TITLES, type LegalDoc } from '../legal/config';

// Páginas legales públicas: tratamiento de datos personales, cookies y
// condiciones de uso. Se abren sin sesión (desde el ingreso) y con ella (desde
// el menú del usuario), y se descargan aparte del paquete principal.
//
// Describen lo que la plataforma hace de verdad: qué datos guarda, qué cookie
// usa y con qué proveedores trabaja. Si eso cambia en el código, hay que
// cambiarlo aquí. Los datos de la empresa salen de la configuración
// (src/legal/config.ts); el texto es una base que el área jurídica del
// responsable debe revisar antes de darla por definitiva.

const DOCS = Object.keys(LEGAL_PATHS) as LegalDoc[];

/** Quién es el responsable, o el aviso de que falta publicarlo. */
function Responsable() {
  if (!LEGAL_COMPLETO) {
    return (
      <div className="tt-legal-pending" role="note">
        <strong>Datos del responsable pendientes de publicar.</strong> La empresa responsable de esta plataforma aún no
        ha registrado aquí su razón social, domicilio, dirección, correo y teléfono. Mientras tanto, dirige tus
        consultas y reclamos sobre datos personales a tu supervisor o a la mesa de ayuda del ingreso.
      </div>
    );
  }
  return (
    <dl className="tt-legal-data">
      <div>
        <dt>Responsable</dt>
        <dd>
          {LEGAL.razonSocial}
          {LEGAL.nit && `, NIT ${LEGAL.nit}`}
        </dd>
      </div>
      <div>
        <dt>Domicilio</dt>
        <dd>
          {LEGAL.direccion}, {LEGAL.domicilio}
        </dd>
      </div>
      <div>
        <dt>Correo</dt>
        <dd>
          <a href={`mailto:${LEGAL.correo}`}>{LEGAL.correo}</a>
        </dd>
      </div>
      <div>
        <dt>Teléfono</dt>
        <dd>{LEGAL.telefono}</dd>
      </div>
      {LEGAL.area && (
        <div>
          <dt>Atiende las solicitudes</dt>
          <dd>{LEGAL.area}</dd>
        </div>
      )}
    </dl>
  );
}

/** A dónde escribir: el canal configurado o, si falta, el interno. */
function canal(): string {
  if (!LEGAL_COMPLETO) return 'tu supervisor o la mesa de ayuda del ingreso';
  const area = LEGAL.area ? `${LEGAL.area}, ` : '';
  return `${area}al correo ${LEGAL.correo} o en ${LEGAL.direccion}, ${LEGAL.domicilio}`;
}

function Privacidad() {
  return (
    <>
      <p className="tt-legal-lead">
        Esta página explica qué datos personales guarda {APP_NAME}, para qué se usan y cómo ejercer tus derechos, según
        la Ley 1581 de 2012 y el Decreto 1377 de 2013 (compilado en el Decreto 1074 de 2015) de Colombia.
      </p>

      <h2>1. Quién responde por los datos</h2>
      <Responsable />
      {LEGAL.politicaUrl && (
        <p>
          Esta página resume lo que aplica a la plataforma. La política completa del responsable está en{' '}
          <a href={LEGAL.politicaUrl} target="_blank" rel="noopener noreferrer">
            su política de tratamiento de datos personales
          </a>
          .
        </p>
      )}

      <h2>2. Qué datos se guardan y para qué</h2>
      <h3>De las personas que usan la plataforma</h3>
      <p>
        Asesores, supervisores, líderes y administradores. Se guardan la cédula (es el usuario de ingreso), el nombre,
        el correo, el rol, la tienda, regional u operación asignada, la huella de la contraseña (nunca la contraseña),
        las sesiones, con la fecha, la dirección IP y el navegador desde el que se abren, y el registro de lo que cada
        persona hace: solicitudes registradas, tomas, gestiones y cambios de permisos. Al pedir un enlace para la
        contraseña o escribir a la mesa de ayuda quedan además la dirección IP y los datos que se escriban, como el
        celular de contacto.
      </p>
      <p>Se usan para:</p>
      <ul>
        <li>Controlar quién ingresa y qué puede hacer cada rol.</li>
        <li>Asignar el trabajo, dejar trazabilidad de cada gestión y medir la operación en los informes.</li>
        <li>Enviar avisos sobre la propia cuenta (recuperar la contraseña, respuesta de la mesa de ayuda).</li>
        <li>Prevenir y revisar accesos indebidos, fraude o mal uso.</li>
      </ul>

      <h3>De los clientes que piden cancelar o revisar un servicio</h3>
      <p>
        Nombre, tipo y número de documento, teléfonos de contacto, número desde el que se escaneó el código QR,
        operación, producto, motivo de la solicitud, resultado y observaciones de la gestión.
      </p>
      <p>Se usan para:</p>
      <ul>
        <li>Registrar la solicitud que el cliente presentó y contactarlo para atenderla.</li>
        <li>Dejar constancia de lo que se gestionó, cuándo y por quién.</li>
        <li>Medir tiempos de atención y calidad del servicio.</li>
        <li>Atender reclamos del cliente y requerimientos de autoridad competente.</li>
      </ul>
      <p>
        La plataforma no pide datos sensibles (salud, datos biométricos, orientación política o religiosa, entre otros)
        ni está dirigida a menores de edad. Quien registra una gestión no debe escribirlos en las observaciones.
      </p>
      <p>La plataforma no vende estos datos ni los usa para publicidad.</p>

      <h2>3. Autorización</h2>
      <p>
        El tratamiento de datos personales requiere la autorización previa, expresa e informada de su titular, salvo las
        excepciones de la ley. Esta plataforma no recoge por sí misma la autorización del cliente: le corresponde al
        responsable obtenerla por sus propios canales, a más tardar al recoger los datos, y conservar la prueba.
      </p>

      <h2>4. Tus derechos</h2>
      <p>Como titular de los datos puedes, sin costo:</p>
      <ul>
        <li>Conocer, actualizar y rectificar tus datos.</li>
        <li>Pedir prueba de la autorización que diste.</li>
        <li>Saber qué uso se les ha dado.</li>
        <li>
          Revocar la autorización o pedir que se supriman, cuando no exista un deber legal o contractual de
          conservarlos.
        </li>
        <li>
          Presentar una queja ante la Superintendencia de Industria y Comercio, después de haber hecho tu consulta o
          reclamo ante el responsable.
        </li>
      </ul>

      <h2>5. Cómo ejercerlos</h2>
      <p>
        Escribe a {canal()}. Indica tu nombre, tu número de documento, qué necesitas y a dónde responderte.
      </p>
      <ul>
        <li>
          <strong>Consultas:</strong> se responden en máximo 10 días hábiles. Si no es posible, se te informa el motivo
          y la nueva fecha, que no pasa de 5 días hábiles más.
        </li>
        <li>
          <strong>Reclamos</strong> (corregir, actualizar, suprimir o advertir un incumplimiento): se responden en
          máximo 15 días hábiles, prorrogables 8 más con aviso. Si al reclamo le falta información, se te pide
          completarla dentro de los 5 días hábiles siguientes a recibirlo.
        </li>
      </ul>

      <h2>6. Dónde están los datos y quién más interviene</h2>
      <p>
        La plataforma y su base de datos están alojadas en centros de datos de DigitalOcean en Estados Unidos. Los
        correos al personal (recuperar la contraseña y mesa de ayuda) se envían con el servicio Resend. Cuando la
        verificación contra programas automáticos está activa, la pantalla de ingreso usa Cloudflare Turnstile, que
        recibe la dirección IP y datos técnicos del navegador. Estos proveedores actúan por cuenta del responsable y
        solo para prestar su servicio.
      </p>

      <h2>7. Cómo se protegen</h2>
      <ul>
        <li>Toda la comunicación viaja cifrada (HTTPS).</li>
        <li>La cédula y los teléfonos de los clientes y el correo del personal se guardan cifrados en la base de datos.</li>
        <li>
          En las listas y búsquedas la cédula y los teléfonos se muestran ocultos; solo los ve completos el asesor que
          tiene tomada la solicitud.
        </li>
        <li>Cada rol ve únicamente lo que necesita, y el servidor lo comprueba en cada consulta.</li>
        <li>La sesión se cierra sola tras un tiempo sin actividad y la cuenta se bloquea tras varios intentos fallidos.</li>
      </ul>

      <h2>8. Cuánto tiempo se conservan</h2>
      <p>
        La base de datos está vigente mientras la plataforma se use para las finalidades de esta página. Cada dato se
        conserva el tiempo razonable y necesario para esas finalidades y para las obligaciones legales y contractuales
        del responsable, que debe suprimirlo cuando ya no se necesite.
      </p>

      <h2>9. Vigencia y cambios</h2>
      <p>
        {LEGAL.vigencia ? `Esta política rige desde el ${LEGAL.vigencia}. ` : ''}
        Los cambios importantes se publican en esta misma página antes de aplicarse.
      </p>
    </>
  );
}

function Cookies() {
  return (
    <>
      <p className="tt-legal-lead">
        {APP_NAME} solo usa lo indispensable para que puedas ingresar y trabajar. No usa cookies de publicidad, de
        analítica ni de redes sociales, y no comparte tu navegación con nadie para mercadeo.
      </p>

      <h2>Qué se guarda en tu navegador</h2>
      <div className="tt-legal-table-wrap">
        <table className="tt-legal-table">
          <thead>
            <tr>
              <th scope="col">Nombre</th>
              <th scope="col">Tipo</th>
              <th scope="col">Para qué sirve</th>
              <th scope="col">Cuánto dura</th>
            </tr>
          </thead>
          <tbody>
            <tr>
              <td data-label="Nombre">
                <code>tt_refresh</code>
              </td>
              <td data-label="Tipo">Cookie propia, técnica y necesaria</td>
              <td data-label="Para qué sirve">
                Mantiene tu sesión abierta después de ingresar. El código de la página no puede leerla, solo viaja por
                conexión cifrada y no se envía a otros sitios.
              </td>
              <td data-label="Cuánto dura">
                Hasta que cierras sesión, pasas un tiempo sin actividad o termina la jornada de la sesión.
              </td>
            </tr>
            <tr>
              <td data-label="Nombre">
                <code>tt:inicio</code>
              </td>
              <td data-label="Tipo">Almacenamiento local del navegador</td>
              <td data-label="Para qué sirve">
                Recuerda cuál fue la última pantalla de inicio (por ejemplo, Informes) para abrirla más rápido. No
                contiene ningún dato personal.
              </td>
              <td data-label="Cuánto dura">Hasta que borras los datos del sitio en el navegador.</td>
            </tr>
          </tbody>
        </table>
      </div>

      <h2>Verificación contra programas automáticos</h2>
      <p>
        Cuando está activa, la pantalla de ingreso muestra una verificación de Cloudflare Turnstile dentro de un marco
        de Cloudflare. Para decidir si quien ingresa es una persona, Cloudflare recibe la dirección IP y datos técnicos
        del navegador y puede usar almacenamiento técnico propio con ese único fin. No se usa para publicidad.
      </p>

      <h2>Por qué no ves un panel para aceptar o rechazar</h2>
      <p>
        Porque no hay cookies opcionales que elegir: sin la cookie de sesión no es posible ingresar. Si más adelante la
        plataforma incorpora cookies que no sean indispensables, antes se te pedirá tu consentimiento.
      </p>

      <h2>Cómo borrarlas</h2>
      <p>
        Al cerrar sesión la cookie se elimina. También puedes borrar o bloquear las cookies y los datos del sitio desde
        la configuración de tu navegador; si las bloqueas, no podrás iniciar sesión.
      </p>

      <p>
        El uso de tus datos personales se explica en <Link to={LEGAL_PATHS.privacidad}>Tratamiento de datos personales</Link>.
      </p>
    </>
  );
}

function Terminos() {
  return (
    <>
      <p className="tt-legal-lead">
        {APP_NAME} es una herramienta interna de trabajo. Al ingresar aceptas estas condiciones, además de las políticas
        internas de tu empresa.
      </p>

      <h2>1. Quién puede usarla</h2>
      <p>
        Solo el personal autorizado, con la cuenta que se le asignó. La cuenta es personal e intransferible: no prestes
        tu usuario ni tu contraseña, y cierra la sesión al dejar el equipo. Lo que se haga con tu cuenta queda a tu
        nombre.
      </p>

      <h2>2. Los datos de los clientes son confidenciales</h2>
      <ul>
        <li>Úsalos únicamente para atender la solicitud que estás gestionando.</li>
        <li>
          No los copies, fotografíes, descargues ni compartas por fuera de la plataforma y de los canales que autoriza
          tu empresa.
        </li>
        <li>No consultes clientes por curiosidad ni por encargo de terceros.</li>
        <li>No escribas datos sensibles ni opiniones personales en las observaciones.</li>
      </ul>

      <h2>3. La actividad queda registrada</h2>
      <p>
        Los ingresos, las solicitudes registradas, las tomas, las gestiones y los cambios de permisos quedan registrados
        con fecha y hora, y pueden revisarse en auditorías o investigaciones internas.
      </p>

      <h2>4. Si algo sale mal</h2>
      <p>
        Avisa de inmediato a tu supervisor o a la mesa de ayuda si pierdes el control de tu cuenta, ves datos que no te
        corresponden o sospechas de un acceso indebido.
      </p>

      <h2>5. Mal uso</h2>
      <p>
        El uso indebido de la plataforma o de los datos puede dar lugar a la suspensión de la cuenta, a las medidas
        disciplinarias o contractuales que correspondan y a responsabilidad legal. El acceso abusivo a sistemas y la
        violación de datos personales son delitos en Colombia (Ley 1273 de 2009).
      </p>

      <h2>6. Disponibilidad</h2>
      <p>
        La plataforma puede tener pausas cortas por mantenimiento o actualización. Si no puedes ingresar, usa la mesa de
        ayuda de la pantalla de ingreso.
      </p>

      <p>
        Lee también <Link to={LEGAL_PATHS.privacidad}>Tratamiento de datos personales</Link> y{' '}
        <Link to={LEGAL_PATHS.cookies}>Cookies</Link>.
      </p>
    </>
  );
}

const BODY: Record<LegalDoc, () => ReactNode> = {
  privacidad: Privacidad,
  cookies: Cookies,
  terminos: Terminos,
};

export default function Legal({ doc }: { doc: LegalDoc }) {
  const Body = BODY[doc];

  useEffect(() => {
    const previous = document.title;
    document.title = `${LEGAL_TITLES[doc]} · ${APP_NAME}`;
    window.scrollTo(0, 0);
    return () => {
      document.title = previous;
    };
  }, [doc]);

  return (
    <div className="tt-legal">
      <header className="tt-legal-top">
        <div className="tt-legal-top-inner">
          <Link to="/" className="tt-legal-brand" aria-label={`Volver a ${APP_NAME}`}>
            <Logo height={30} inverted />
            <span>{APP_NAME}</span>
          </Link>
          <Link to="/" className="tt-legal-back">
            Volver
          </Link>
        </div>
      </header>
      <main className="tt-legal-main">
        <nav className="tt-legal-nav" aria-label="Documentos legales">
          {DOCS.map((d) => (
            <Link key={d} to={LEGAL_PATHS[d]} className={d === doc ? 'is-active' : undefined} aria-current={d === doc ? 'page' : undefined}>
              {LEGAL_TITLES[d]}
            </Link>
          ))}
        </nav>
        <article className="tt-legal-doc">
          <h1>{LEGAL_TITLES[doc]}</h1>
          <Body />
        </article>
      </main>
    </div>
  );
}
