package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Verificación anti-bot con Cloudflare Turnstile. El navegador resuelve el
// desafío y envía un token con el ingreso; aquí se comprueba con Cloudflare
// antes de mirar la contraseña. Un token sirve una sola vez y vence a los 5
// minutos.
//
// Se activa definiendo TURNSTILE_SITE_KEY (pública, la usa el navegador) y
// TURNSTILE_SECRET_KEY (secreta). Sin ellas el ingreso no pide verificación,
// que es lo esperado en desarrollo local.
const (
	turnstileDefaultURL = "https://challenges.cloudflare.com/turnstile/v0/siteverify"
	turnstileTokenMax   = 2048
)

type turnstile struct {
	siteKey   string
	secret    string
	verifyURL string
	client    *http.Client
}

func newTurnstile(siteKey, secret, verifyURL string) (*turnstile, error) {
	siteKey, secret = strings.TrimSpace(siteKey), strings.TrimSpace(secret)
	if (siteKey == "") != (secret == "") {
		return nil, errors.New("define TURNSTILE_SITE_KEY y TURNSTILE_SECRET_KEY juntas, o ninguna para desactivar la verificación anti-bot")
	}
	if verifyURL == "" {
		verifyURL = turnstileDefaultURL
	}
	return &turnstile{siteKey: siteKey, secret: secret, verifyURL: verifyURL,
		client: &http.Client{Timeout: 6 * time.Second}}, nil
}

func (t *turnstile) enabled() bool { return t != nil && t.secret != "" }

// verify comprueba el token con Cloudflare. Devuelve false si el token no es
// válido (falta, venció o ya se usó) y un error si no se pudo consultar a
// Cloudflare: en ese caso tampoco se deja ingresar.
func (t *turnstile) verify(ctx context.Context, token, ip string) (bool, error) {
	if token == "" || len(token) > turnstileTokenMax {
		return false, nil
	}
	form := url.Values{"secret": {t.secret}, "response": {token}}
	if ip != "" {
		form.Set("remoteip", ip)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.verifyURL, strings.NewReader(form.Encode()))
	if err != nil {
		return false, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	res, err := t.client.Do(req)
	if err != nil {
		return false, err
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, 1<<16))
	if err != nil {
		return false, err
	}
	if res.StatusCode >= 500 {
		return false, fmt.Errorf("turnstile respondió %d", res.StatusCode)
	}
	var out struct {
		Success    bool     `json:"success"`
		ErrorCodes []string `json:"error-codes"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return false, fmt.Errorf("respuesta de turnstile ilegible: %w", err)
	}
	if !out.Success {
		for _, code := range out.ErrorCodes {
			// Estos códigos no son culpa del visitante: la llave secreta está
			// mal configurada o Cloudflare falló.
			if code == "missing-input-secret" || code == "invalid-input-secret" || code == "internal-error" {
				return false, fmt.Errorf("turnstile rechazó la verificación: %s", code)
			}
		}
	}
	return out.Success, nil
}
