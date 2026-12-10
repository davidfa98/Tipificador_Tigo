package db

import (
	"strings"
	"testing"
)

// Con DB_REQUIRE_TLS la conexión queda siempre cifrada, diga lo que diga la
// cadena: ni el intento principal ni los de respaldo pueden ir en claro.
func TestParseConfigForcesTLS(t *testing.T) {
	cases := []struct {
		name   string
		dsn    string
		forced bool
	}{
		{"url sin sslmode", "postgres://u:p@db.example.com:25061/pool", true},
		{"url con otros parámetros", "postgresql://u:p@db.example.com:25061/pool?connect_timeout=5", true},
		{"url con sslmode=disable", "postgres://u:p@db.example.com:5432/app?sslmode=disable", true},
		{"url con sslmode=prefer", "postgres://u:p@db.example.com:5432/app?sslmode=prefer", true},
		{"url con sslmode=allow", "postgres://u:p@db.example.com:5432/app?sslmode=allow", true},
		{"url con sslmode=require", "postgres://u:p@db.example.com:25060/app?sslmode=require", false},
		{"url con sslmode=verify-full", "postgres://u:p@db.example.com:25060/app?sslmode=verify-full", false},
		{"clave=valor sin sslmode", "host=db.example.com port=25061 user=u password=p dbname=pool", true},
		{"clave=valor con sslmode=disable", "host=db.example.com user=u password=p dbname=app sslmode=disable", true},
		{"clave=valor con sslmode=require", "host=db.example.com user=u password=p dbname=app sslmode=require", false},
		{"varios servidores", "postgres://u:p@a.example.com:5432,b.example.com:5432/app", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// La variable de entorno estándar no debe poder desactivar el cifrado.
			t.Setenv("PGSSLMODE", "disable")
			cfg, forced, err := parseConfig(tc.dsn, true)
			if err != nil {
				t.Fatalf("error inesperado: %v", err)
			}
			if forced != tc.forced {
				t.Errorf("forced = %v, se esperaba %v", forced, tc.forced)
			}
			if !alwaysTLS(cfg.ConnConfig) {
				t.Error("la conexión puede establecerse sin cifrar")
			}
		})
	}
}

// Al forzar el cifrado no se pierde ningún dato de la cadena, aunque la
// contraseña traiga caracteres especiales.
func TestParseConfigKeepsCredentials(t *testing.T) {
	cfg, forced, err := parseConfig("postgres://doadmin:a%40b%2Fc%3Ad%25e@db.example.com:25061/poolapp?connect_timeout=7", true)
	if err != nil {
		t.Fatal(err)
	}
	cc := cfg.ConnConfig
	if !forced || cc.User != "doadmin" || cc.Password != "a@b/c:d%e" || cc.Host != "db.example.com" ||
		cc.Port != 25061 || cc.Database != "poolapp" || cc.ConnectTimeout.Seconds() != 7 {
		t.Errorf("la cadena cambió al forzar el cifrado: user=%q host=%q port=%d db=%q timeout=%v forced=%v",
			cc.User, cc.Host, cc.Port, cc.Database, cc.ConnectTimeout, forced)
	}
	if cc.TLSConfig == nil || cc.TLSConfig.ServerName != "db.example.com" {
		t.Error("la conexión cifrada no lleva el nombre del servidor")
	}
}

// Sin DB_REQUIRE_TLS (desarrollo local) la cadena se respeta tal cual.
func TestParseConfigLocalKeepsPlain(t *testing.T) {
	cfg, forced, err := parseConfig("postgres://u:p@localhost:5432/app?sslmode=disable", false)
	if err != nil {
		t.Fatal(err)
	}
	if forced || cfg.ConnConfig.TLSConfig != nil {
		t.Error("en local no se debe forzar el cifrado")
	}
}

// Una cadena inválida se rechaza sin mostrar la contraseña.
func TestParseConfigInvalid(t *testing.T) {
	for _, requireTLS := range []bool{false, true} {
		_, _, err := parseConfig("postgres://u:secreto123@db.example.com:noesunpuerto/app", requireTLS)
		if err == nil {
			t.Fatal("se esperaba un error")
		}
		if strings.Contains(err.Error(), "secreto123") {
			t.Errorf("el error muestra la contraseña: %v", err)
		}
	}
	// El texto que queda cuando la plataforma no reemplaza la variable.
	_, _, err := parseConfig("${db.poolapp.DATABASE_URL}", true)
	if err == nil || !strings.Contains(err.Error(), "sin reemplazar") {
		t.Errorf("se esperaba el aviso de variable sin reemplazar, se obtuvo: %v", err)
	}
}
