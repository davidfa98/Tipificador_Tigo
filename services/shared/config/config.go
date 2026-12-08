// Package config lee la configuración desde variables de entorno.
package config

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

// Get devuelve la variable o el valor por defecto si está vacía.
func Get(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}

// Must devuelve la variable o un error si no está definida.
func Must(key string) (string, error) {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return "", fmt.Errorf("falta la variable de entorno obligatoria %s", key)
	}
	return v, nil
}

// Int lee un entero; ante un valor inválido usa el valor por defecto.
func Int(key string, def int) int {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return def
}

// Bool lee un booleano (true/false/1/0).
func Bool(key string, def bool) bool {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		if b, err := strconv.ParseBool(v); err == nil {
			return b
		}
	}
	return def
}

// Minutes lee una duración expresada en minutos.
func Minutes(key string, def int) time.Duration {
	return time.Duration(Int(key, def)) * time.Minute
}

// Seconds lee una duración expresada en segundos.
func Seconds(key string, def int) time.Duration {
	return time.Duration(Int(key, def)) * time.Second
}
