package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	htmltemplate "html/template"
	"io"
	"log/slog"
	"net/http"
	"strings"
	texttemplate "text/template"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/davidfa98/Tipificador_Tigo/services/shared/config"
	"github.com/davidfa98/Tipificador_Tigo/services/shared/pii"
)

// Avisos por correo de la mesa de ayuda.
//
// Al recibir un caso nuevo, el usuario de esa cédula recibe un correo con el
// número de caso; al cerrarlo, otro con el resultado y la nota de quien lo
// atendió. Van al correo que tiene registrado (el caso lo copia al llegar), no
// a uno que escriba quien llena el formulario. Son solo informativos: salen de
// una dirección que no recibe respuestas.
//
//   - Se envían en segundo plano, desde la cola mesa_ayuda_correos. Guardar el
//     caso no espera al proveedor: si el proveedor falla, el formulario sigue
//     funcionando y el aviso se reintenta.
//   - Proveedor: Resend, por su API web (DigitalOcean bloquea los puertos de
//     correo). Sin RESEND_API_KEY no se envía nada y los avisos quedan
//     pendientes; un aviso que pasa 24 horas sin salir ya no se envía.
//   - El formulario es público: cualquiera puede escribir una cédula ajena.
//     Por eso el aviso saluda con el nombre registrado y le dice al dueño qué
//     hacer si él no envió la solicitud; solo se avisa al crear un caso nuevo
//     (insistir no envía otro), hay tope de avisos por dirección en 24 horas
//     y el correo no copia el texto libre del formulario. Nunca lleva
//     contraseñas.
//   - Con varias copias del servicio, cada aviso lo toma una sola (FOR UPDATE
//     SKIP LOCKED) y la llave de idempotencia evita duplicados si una copia se
//     cae a mitad de un envío.
const (
	mailTipoRecibido = "RECIBIDO"
	mailTipoCerrado  = "CERRADO"

	mailPendiente = "PENDIENTE"
	mailEnviado   = "ENVIADO"
	mailFallido   = "FALLIDO"
	mailOmitido   = "OMITIDO"

	mailDefaultFrom   = "Mesa de ayuda <no-responder@avisos.gestioncancelaciones.com>"
	mailDefaultAPIURL = "https://api.resend.com/emails"
	// mailLease es cuánto se reserva un aviso para una copia mientras lo envía.
	mailLease = "10 minutes"
	// mailMaxAge: un aviso que no salió en este tiempo ya no se envía.
	mailMaxAge   = "24 hours"
	mailBatch    = 10
	mailErrorMax = 300
	mailEvery    = time.Minute
)

// mailBackoff es la espera antes de cada reintento. Después del último, el
// aviso queda FALLIDO.
var mailBackoff = []time.Duration{time.Minute, 5 * time.Minute, 15 * time.Minute, time.Hour, 3 * time.Hour}

// mailConfig es la configuración de los avisos.
type mailConfig struct {
	apiKey string
	apiURL string
	from   string
	// appURL es la dirección de la plataforma, para el botón "Ingresar".
	appURL string
	// perAddress es el tope de avisos de recibido a una misma dirección en 24
	// horas. 0 lo quita.
	perAddress int
	timeout    time.Duration
	loc        *time.Location
}

func mailConfigFromEnv() mailConfig {
	loc, err := time.LoadLocation(config.Get("APP_TIMEZONE", "America/Bogota"))
	if err != nil {
		slog.Warn("zona horaria inválida para los correos: se usa UTC", "err", err)
		loc = time.UTC
	}
	return mailConfig{
		apiKey:     strings.TrimSpace(config.Get("RESEND_API_KEY", "")),
		apiURL:     config.Get("MAIL_API_URL", mailDefaultAPIURL),
		from:       config.Get("MAIL_FROM", mailDefaultFrom),
		appURL:     strings.TrimRight(config.Get("APP_PUBLIC_URL", ""), "/"),
		perAddress: config.Int("HELPDESK_MAIL_PER_ADDRESS", 3),
		timeout:    config.Seconds("MAIL_TIMEOUT_SECONDS", 15),
		loc:        loc,
	}
}

// enabled dice si hay con qué enviar los avisos.
func (c mailConfig) enabled() bool { return c.apiKey != "" }

// mailMessage es un correo listo para enviar.
type mailMessage struct {
	To      string
	Subject string
	HTML    string
	Text    string
	// IdempotencyKey evita que el proveedor envíe dos veces el mismo aviso.
	IdempotencyKey string
}

// mailSender envía un correo y devuelve el id que le dio el proveedor.
type mailSender interface {
	Send(ctx context.Context, m mailMessage) (string, error)
}

// mailError es un rechazo del proveedor. Los errores 4xx (salvo 408 y 429) son
// definitivos: reintentar no los arregla.
type mailError struct {
	status int
	msg    string
}

func (e *mailError) Error() string {
	return fmt.Sprintf("el proveedor respondió %d: %s", e.status, e.msg)
}

func (e *mailError) permanent() bool {
	return e.status >= 400 && e.status < 500 && e.status != http.StatusRequestTimeout &&
		e.status != http.StatusTooManyRequests
}

// resendSender envía por la API de Resend.
type resendSender struct {
	url, key, from string
	client         *http.Client
}

func (s *resendSender) Send(ctx context.Context, m mailMessage) (string, error) {
	body, err := json.Marshal(map[string]any{
		"from": s.from, "to": []string{m.To}, "subject": m.Subject, "html": m.HTML, "text": m.Text,
		"tags": []map[string]string{{"name": "origen", "value": "mesa-de-ayuda"}},
	})
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.url, bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+s.key)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "tipificador-gateway")
	if m.IdempotencyKey != "" {
		req.Header.Set("Idempotency-Key", m.IdempotencyKey)
	}
	res, err := s.client.Do(req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(res.Body, 64<<10))
	var out struct {
		ID      string `json:"id"`
		Message string `json:"message"`
	}
	_ = json.Unmarshal(raw, &out)
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		msg := out.Message
		if msg == "" {
			msg = http.StatusText(res.StatusCode)
		}
		return "", &mailError{status: res.StatusCode, msg: msg}
	}
	return out.ID, nil
}

// helpDeskMailer envía los avisos pendientes de la cola.
type helpDeskMailer struct {
	pool   *pgxpool.Pool
	cipher *pii.Cipher
	cfg    mailConfig
	sender mailSender
	labels func() map[string]string
	wake   chan struct{}
}

func newHelpDeskMailer(pool *pgxpool.Pool, cipher *pii.Cipher, cfg mailConfig, labels func() map[string]string) *helpDeskMailer {
	m := &helpDeskMailer{pool: pool, cipher: cipher, cfg: cfg, labels: labels, wake: make(chan struct{}, 1)}
	if cfg.enabled() {
		m.sender = &resendSender{url: cfg.apiURL, key: cfg.apiKey, from: cfg.from, client: &http.Client{Timeout: cfg.timeout}}
	}
	return m
}

// enabled dice si los avisos se envían.
func (m *helpDeskMailer) enabled() bool { return m != nil && m.sender != nil }

// notify despierta al envío porque hay un aviso nuevo. No bloquea.
func (m *helpDeskMailer) notify() {
	if !m.enabled() {
		return
	}
	select {
	case m.wake <- struct{}{}:
	default:
	}
}

// run envía los avisos hasta que ctx termine: al llegar uno nuevo y, para los
// reintentos, cada minuto.
func (m *helpDeskMailer) run(ctx context.Context) {
	if !m.enabled() {
		slog.Warn("avisos por correo de la mesa de ayuda desactivados: define RESEND_API_KEY para enviarlos")
		return
	}
	ticker := time.NewTicker(mailEvery)
	defer ticker.Stop()
	for {
		m.drain(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-m.wake:
		}
	}
}

// drain envía lotes mientras haya avisos listos, con un máximo por vuelta.
func (m *helpDeskMailer) drain(ctx context.Context) {
	for range 20 {
		n, err := m.sendBatch(ctx)
		if err != nil {
			if ctx.Err() == nil {
				slog.Error("avisos por correo: no se pudo leer la cola", "err", err)
			}
			return
		}
		if n < mailBatch {
			return
		}
	}
}

// mailJob es un aviso tomado de la cola.
type mailJob struct {
	id, caso int64
	tipo     string
	intentos int
}

// sendBatch toma hasta mailBatch avisos listos y los envía. Devuelve cuántos tomó.
func (m *helpDeskMailer) sendBatch(ctx context.Context) (int, error) {
	if _, err := m.pool.Exec(ctx, `
		UPDATE mesa_ayuda_correos SET estado = 'OMITIDO', error = 'Venció sin enviarse.'
		 WHERE estado = 'PENDIENTE' AND created_at < now() - $1::interval`, mailMaxAge); err != nil {
		return 0, err
	}
	rows, err := m.pool.Query(ctx, `
		WITH lote AS (
			SELECT id FROM mesa_ayuda_correos
			 WHERE estado = 'PENDIENTE' AND proximo_intento_at <= now()
			 ORDER BY proximo_intento_at, id
			 LIMIT $1
			   FOR UPDATE SKIP LOCKED)
		UPDATE mesa_ayuda_correos m
		   SET intentos = m.intentos + 1, proximo_intento_at = now() + $2::interval
		  FROM lote WHERE m.id = lote.id
		RETURNING m.id, m.caso_id, m.tipo, m.intentos`, mailBatch, mailLease)
	if err != nil {
		return 0, err
	}
	jobs, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (mailJob, error) {
		var j mailJob
		err := r.Scan(&j.id, &j.caso, &j.tipo, &j.intentos)
		return j, err
	})
	if err != nil {
		return 0, err
	}
	for _, j := range jobs {
		m.deliver(ctx, j)
	}
	return len(jobs), nil
}

// deliver arma y envía un aviso, y guarda el resultado.
func (m *helpDeskMailer) deliver(ctx context.Context, j mailJob) {
	msg, err := m.compose(ctx, j)
	if errors.Is(err, errMailNoAddress) {
		m.finish(ctx, j, mailOmitido, "", "El caso no tiene correo.")
		return
	}
	if err != nil {
		slog.Error("avisos por correo: no se pudo armar el aviso", "aviso", j.id, "caso", j.caso, "err", err)
		m.retry(ctx, j, err)
		return
	}
	sendCtx, cancel := context.WithTimeout(ctx, m.cfg.timeout)
	id, err := m.sender.Send(sendCtx, msg)
	cancel()
	if err != nil {
		m.retry(ctx, j, err)
		return
	}
	m.finish(ctx, j, mailEnviado, id, "")
	slog.Info("mesa de ayuda: aviso enviado", "caso", j.caso, "tipo", j.tipo)
}

// retry deja el aviso para otro intento o, si el error es definitivo o se
// acabaron los intentos, lo marca FALLIDO.
func (m *helpDeskMailer) retry(ctx context.Context, j mailJob, cause error) {
	var me *mailError
	isProvider := errors.As(cause, &me)
	permanent := isProvider && me.permanent()
	msg := cause.Error()
	if permanent || j.intentos > len(mailBackoff) {
		// Al registro va solo el código del proveedor: su mensaje puede
		// repetir la dirección de la persona. El mensaje completo queda en
		// el aviso, que solo ve quien atiende la bandeja.
		attrs := []any{"caso", j.caso, "tipo", j.tipo, "intentos", j.intentos}
		if isProvider {
			attrs = append(attrs, "estado_http", me.status)
		} else {
			attrs = append(attrs, "err", msg)
		}
		slog.Warn("mesa de ayuda: el aviso no se pudo enviar", attrs...)
		m.finish(ctx, j, mailFallido, "", msg)
		return
	}
	wait := mailBackoff[j.intentos-1]
	if _, err := m.pool.Exec(ctx, `
		UPDATE mesa_ayuda_correos SET proximo_intento_at = now() + $2::interval, error = $3
		 WHERE id = $1::bigint`, j.id, fmt.Sprintf("%d seconds", int(wait.Seconds())), clipError(msg)); err != nil {
		slog.Error("avisos por correo: no se pudo programar el reintento", "aviso", j.id, "err", err)
	}
}

func (m *helpDeskMailer) finish(ctx context.Context, j mailJob, estado, providerID, errMsg string) {
	var pid, e *string
	if providerID != "" {
		pid = &providerID
	}
	if errMsg != "" {
		clipped := clipError(errMsg)
		e = &clipped
	}
	if _, err := m.pool.Exec(ctx, `
		UPDATE mesa_ayuda_correos
		   SET estado = $2, proveedor_id = $3, error = $4,
		       enviado_at = CASE WHEN $2 = 'ENVIADO' THEN now() END
		 WHERE id = $1::bigint`, j.id, estado, pid, e); err != nil {
		slog.Error("avisos por correo: no se pudo guardar el resultado", "aviso", j.id, "err", err)
	}
}

func clipError(s string) string {
	s = strings.ToValidUTF8(s, "")
	if utf8.RuneCountInString(s) <= mailErrorMax {
		return s
	}
	return string([]rune(s)[:mailErrorMax])
}

var errMailNoAddress = errors.New("el caso no tiene correo")

// compose arma el aviso j con los datos del caso.
func (m *helpDeskMailer) compose(ctx context.Context, j mailJob) (mailMessage, error) {
	var c mailCase
	var correo *string
	// Se saluda con el nombre registrado del usuario, no con el que se
	// escribió en el formulario.
	err := m.pool.QueryRow(ctx, `
		SELECT c.id, c.motivo, coalesce(u.full_name, c.nombre), c.telefono_contacto, c.correo, c.estado,
		       c.nota_atencion, c.created_at, c.atendido_at
		  FROM mesa_ayuda_casos c
		  LEFT JOIN users u ON u.username = c.cedula
		 WHERE c.id = $1::bigint`, j.caso).
		Scan(&c.ID, &c.Motivo, &c.Nombre, &c.Telefono, &correo, &c.Estado, &c.Nota, &c.CreatedAt, &c.AtendidoAt)
	if err != nil {
		return mailMessage{}, err
	}
	if correo == nil {
		return mailMessage{}, errMailNoAddress
	}
	to, err := m.cipher.Decrypt(pii.Email, *correo)
	if err != nil {
		return mailMessage{}, err
	}
	if c.Telefono, err = m.cipher.Decrypt(pii.Phone, c.Telefono); err != nil {
		return mailMessage{}, err
	}
	c.MotivoLabel = c.Motivo
	if label, ok := m.labels()[c.Motivo]; ok {
		c.MotivoLabel = label
	}
	msg, err := renderHelpDeskMail(j.tipo, c, m.cfg)
	if err != nil {
		return mailMessage{}, err
	}
	msg.To = to
	msg.IdempotencyKey = fmt.Sprintf("mesa-ayuda-aviso-%d", j.id)
	return msg, nil
}

// mailCase son los datos del caso que usan los avisos.
type mailCase struct {
	ID          int64
	Motivo      string
	MotivoLabel string
	Nombre      string
	Telefono    string
	Estado      string
	Nota        *string
	CreatedAt   time.Time
	AtendidoAt  *time.Time
}

// helpDeskCaseNumber es el número de caso que ve la persona: MA-000123.
func helpDeskCaseNumber(id int64) string { return fmt.Sprintf("MA-%06d", id) }

// Plantillas ------------------------------------------------------------------

// mailData es lo que llena la plantilla de un aviso.
type mailData struct {
	Asunto     string
	Resumen    string
	Titulo     string
	Acento     string
	Nombre     string
	Intro      string
	Caso       string
	Datos      []mailDato
	NotaTitulo string
	Nota       string
	Parrafos   []string
	Boton      string
	// BotonTexto es el texto del botón; vacío es "Ingresar a la plataforma".
	BotonTexto string
	Pie        string
}

type mailDato struct{ Etiqueta, Valor string }

// Colores de la plataforma.
const (
	colorCian    = "#00C9F4"
	colorVerde   = "#00F52D"
	colorAmbar   = "#FFBF01"
	mailSecurity = "Nunca te pediremos tu contraseña ni te la enviaremos por correo. Si alguien te la pide, no la compartas."
	mailNoReply  = "Este es un correo automático: no lo respondas, nadie lee las respuestas."
)

// motivos de acceso: los que pueden terminar en una contraseña nueva, que se
// entrega por llamada. CODIGO_DOS_PASOS ya no se ofrece (la verificación en
// dos pasos se retiró), pero sigue aquí por los casos que quedaron abiertos.
var mailAccessReasons = map[string]bool{"OLVIDE_CONTRASENA": true, "USUARIO_BLOQUEADO": true, "CODIGO_DOS_PASOS": true}

// renderHelpDeskMail arma el asunto y los cuerpos (HTML y texto) del aviso.
func renderHelpDeskMail(tipo string, c mailCase, cfg mailConfig) (mailMessage, error) {
	numero := helpDeskCaseNumber(c.ID)
	d := mailData{Nombre: c.Nombre, Caso: numero, Boton: cfg.appURL}
	recibida := mailDate(c.CreatedAt, cfg.loc)
	switch {
	case tipo == mailTipoRecibido:
		d.Asunto = "Recibimos tu solicitud · Caso " + numero
		d.Resumen = "Caso " + numero + ": " + c.MotivoLabel + "."
		d.Titulo = "Recibimos tu solicitud"
		d.Acento = colorCian
		d.Intro = "Tu solicitud llegó a la mesa de ayuda. Guarda este número por si necesitas preguntar por ella."
		d.Datos = []mailDato{{"Motivo", c.MotivoLabel}, {"Recibida", recibida}}
		d.Parrafos = []string{"Te responderemos en un máximo de 2 horas hábiles."}
		if mailAccessReasons[c.Motivo] {
			d.Parrafos = append(d.Parrafos, fmt.Sprintf(
				"Antes de cambiar algo en tu cuenta confirmaremos que eres tú. Si necesitas una contraseña nueva, "+
					"te llamaremos al celular terminado en %s para dártela.", lastDigits(c.Telefono, 3)))
		}
		d.Boton = ""
		d.Pie = "Si no hiciste esta solicitud, avísale a tu supervisor: alguien la envió con tu cédula."
	case tipo == mailTipoCerrado && c.Estado == helpDeskEstadoResuelto:
		d.Asunto = "Tu caso " + numero + " quedó resuelto"
		d.Resumen = "La mesa de ayuda resolvió tu caso " + numero + "."
		d.Titulo = "Tu caso quedó resuelto"
		d.Acento = colorVerde
		d.Intro = "La mesa de ayuda atendió tu solicitud."
		d.Datos = []mailDato{{"Motivo", c.MotivoLabel}, {"Recibida", recibida}, {"Resuelta", mailDatePtr(c.AtendidoAt, cfg.loc)}}
		d.NotaTitulo = "Lo que hicimos"
		if mailAccessReasons[c.Motivo] {
			d.Parrafos = []string{"Si te dimos una contraseña temporal, la plataforma te pedirá cambiarla en tu primer ingreso."}
		}
		d.Pie = "Si el problema sigue, envía una nueva solicitud desde el botón Mesa de ayuda de la pantalla de ingreso."
	case tipo == mailTipoCerrado && c.Estado == helpDeskEstadoDescartado:
		d.Asunto = "Tu caso " + numero + " se cerró"
		d.Resumen = "La mesa de ayuda cerró tu caso " + numero + "."
		d.Titulo = "Cerramos tu caso"
		d.Acento = colorAmbar
		d.Intro = "La mesa de ayuda cerró tu solicitud sin hacer cambios en tu cuenta."
		d.Datos = []mailDato{{"Motivo", c.MotivoLabel}, {"Recibida", recibida}, {"Cerrada", mailDatePtr(c.AtendidoAt, cfg.loc)}}
		d.NotaTitulo = "Motivo del cierre"
		d.Parrafos = []string{"Si sigues necesitando ayuda, envía una nueva solicitud desde el botón Mesa de ayuda de la pantalla de ingreso."}
		d.Pie = ""
	default:
		return mailMessage{}, fmt.Errorf("aviso %s de un caso en estado %s", tipo, c.Estado)
	}
	if tipo == mailTipoCerrado && c.Nota != nil {
		d.Nota = *c.Nota
	}
	var html, text bytes.Buffer
	if err := mailHTML.Execute(&html, d); err != nil {
		return mailMessage{}, err
	}
	if err := mailText.Execute(&text, d); err != nil {
		return mailMessage{}, err
	}
	return mailMessage{Subject: d.Asunto, HTML: html.String(), Text: text.String()}, nil
}

func lastDigits(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[len(s)-n:]
}

var mailMonths = [...]string{"enero", "febrero", "marzo", "abril", "mayo", "junio", "julio", "agosto",
	"septiembre", "octubre", "noviembre", "diciembre"}

// mailDate escribe la fecha como se lee en Colombia: 16 de diciembre de 2026, 3:05 p. m.
func mailDate(t time.Time, loc *time.Location) string {
	t = t.In(loc)
	h, ampm := t.Hour(), "a. m."
	if h >= 12 {
		ampm = "p. m."
	}
	h = (h+11)%12 + 1
	return fmt.Sprintf("%d de %s de %d, %d:%02d %s", t.Day(), mailMonths[t.Month()-1], t.Year(), h, t.Minute(), ampm)
}

func mailDatePtr(t *time.Time, loc *time.Location) string {
	if t == nil {
		return "—"
	}
	return mailDate(*t, loc)
}

// mailHTML es el cuerpo HTML. Usa tablas y estilos en línea, que es lo que
// leen bien todos los clientes de correo. html/template escapa cada dato.
//
// Los fondos van como background-color y, en las tablas, también como bgcolor:
// los filtros de correo no deseado no entienden la forma corta "background" y
// toman el texto blanco del encabezado y del botón por texto oculto (blanco
// sobre blanco), que es una señal de spam.
var mailHTML = htmltemplate.Must(htmltemplate.New("aviso").Parse(`<!DOCTYPE html>
<html lang="es">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="color-scheme" content="light">
<title>{{.Asunto}}</title>
</head>
<body bgcolor="#f3f5fb" style="margin:0;padding:0;background-color:#f3f5fb;font-family:Arial,Helvetica,sans-serif;color:#1b1f3b;">
<div style="display:none;max-height:0;overflow:hidden;opacity:0;">{{.Resumen}}</div>
<table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0" bgcolor="#f3f5fb" style="background-color:#f3f5fb;">
<tr><td align="center" style="padding:24px 12px;">
<table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0" bgcolor="#ffffff" style="max-width:560px;background-color:#ffffff;border-radius:16px;overflow:hidden;">
<tr><td bgcolor="#0119B9" style="background-color:#0119B9;padding:22px 28px;color:#ffffff;">
<div style="font-size:13px;letter-spacing:0.3px;color:#dfe4ff;">Gestión de Cancelaciones · Mesa de ayuda</div>
<div style="font-size:22px;font-weight:bold;margin-top:6px;color:#ffffff;">{{.Titulo}}</div>
</td></tr>
<tr><td bgcolor="{{.Acento}}" style="height:5px;line-height:5px;font-size:0;background-color:{{.Acento}};">&nbsp;</td></tr>
<tr><td style="padding:26px 28px 6px;">
<p style="margin:0 0 12px;font-size:16px;">Hola, {{.Nombre}}:</p>
<p style="margin:0 0 18px;font-size:15px;line-height:1.5;">{{.Intro}}</p>
{{if .Caso}}<table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0" bgcolor="#f3f5fb" style="background-color:#f3f5fb;border-radius:12px;">
<tr><td style="padding:16px 18px;">
<div style="font-size:12px;color:#5b6180;text-transform:uppercase;letter-spacing:0.5px;">Número de caso</div>
<div style="font-size:26px;font-weight:bold;color:#0119B9;margin:2px 0 10px;">{{.Caso}}</div>
{{range .Datos}}<div style="font-size:14px;margin:4px 0;line-height:1.4;"><span style="color:#5b6180;">{{.Etiqueta}}:</span> <strong>{{.Valor}}</strong></div>
{{end}}</td></tr>
</table>{{end}}
{{if .Nota}}<div style="margin:18px 0 0;padding:14px 16px;border-left:4px solid #00C9F4;background-color:#effbfe;border-radius:8px;font-size:14px;line-height:1.5;white-space:pre-line;"><div style="font-size:12px;color:#5b6180;text-transform:uppercase;letter-spacing:0.5px;margin-bottom:4px;white-space:normal;">{{.NotaTitulo}}</div>{{.Nota}}</div>
{{end}}{{range .Parrafos}}<p style="margin:18px 0 0;font-size:15px;line-height:1.5;">{{.}}</p>
{{end}}{{if .Boton}}<p style="margin:22px 0 4px;"><a href="{{.Boton}}" style="display:inline-block;background-color:#0119B9;color:#ffffff;text-decoration:none;font-weight:bold;font-size:15px;padding:12px 22px;border-radius:10px;">{{if .BotonTexto}}{{.BotonTexto}}{{else}}Ingresar a la plataforma{{end}}</a></p>
{{end}}<div style="margin:22px 0 6px;padding:12px 14px;border-left:4px solid #FFBF01;background-color:#fff8e1;border-radius:8px;font-size:13px;line-height:1.5;color:#3d2c00;"><strong>Por tu seguridad:</strong> ` + mailSecurity + `</div>
</td></tr>
<tr><td style="padding:14px 28px 24px;font-size:12px;line-height:1.5;color:#7a7f99;">` + mailNoReply + `{{if .Pie}} {{.Pie}}{{end}}</td></tr>
</table>
</td></tr>
</table>
</body>
</html>
`))

// mailText es la versión en texto simple del mismo aviso.
var mailText = texttemplate.Must(texttemplate.New("aviso").Parse(`{{.Titulo}}

Hola, {{.Nombre}}:

{{.Intro}}

{{if .Caso}}Número de caso: {{.Caso}}
{{end}}{{range .Datos}}{{.Etiqueta}}: {{.Valor}}
{{end}}{{if .Nota}}
{{.NotaTitulo}}:
{{.Nota}}
{{end}}{{range .Parrafos}}
{{.}}
{{end}}{{if .Boton}}
{{if .BotonTexto}}{{.BotonTexto}}{{else}}Ingresar a la plataforma{{end}}: {{.Boton}}
{{end}}
Por tu seguridad: ` + mailSecurity + `

` + mailNoReply + `{{if .Pie}} {{.Pie}}{{end}}

Gestión de Cancelaciones · Mesa de ayuda
`))
