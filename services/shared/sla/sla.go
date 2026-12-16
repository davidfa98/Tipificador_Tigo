// Package sla tiene los umbrales del semáforo de antigüedad y del nivel de
// servicio. Se leen de variables de entorno para que la operación los ajuste
// sin tocar código; todos los servicios leen el mismo .env.
package sla

import "github.com/davidfa98/Tipificador_Tigo/services/shared/config"

// Config son los umbrales en minutos y la meta en porcentaje.
type Config struct {
	// VerdeMin: una solicitud con menos minutos desde la radicación va en verde.
	VerdeMin int `json:"verde_min"`
	// AmbarMin: hasta estos minutos va en ámbar; más, en rojo.
	AmbarMin int `json:"ambar_min"`
	// NivelServicioMin: una solicitud se atendió a tiempo si se tomó dentro
	// de estos minutos desde la radicación.
	NivelServicioMin int `json:"nivel_servicio_min"`
	// MetaPct: meta del nivel de servicio, en porcentaje.
	MetaPct int `json:"meta_pct"`
}

// FromEnv lee SLA_VERDE_MIN, SLA_AMBAR_MIN, SLA_NIVEL_SERVICIO_MIN y
// SLA_META_PCT. Un valor fuera de rango vuelve al predeterminado.
func FromEnv() Config {
	c := Config{
		VerdeMin:         config.Int("SLA_VERDE_MIN", 30),
		AmbarMin:         config.Int("SLA_AMBAR_MIN", 60),
		NivelServicioMin: config.Int("SLA_NIVEL_SERVICIO_MIN", 30),
		MetaPct:          config.Int("SLA_META_PCT", 80),
	}
	return c.normalized()
}

func (c Config) normalized() Config {
	if c.VerdeMin < 1 || c.VerdeMin > 24*60 {
		c.VerdeMin = 30
	}
	if c.AmbarMin <= c.VerdeMin || c.AmbarMin > 7*24*60 {
		c.AmbarMin = max(60, c.VerdeMin*2)
	}
	if c.NivelServicioMin < 1 || c.NivelServicioMin > 24*60 {
		c.NivelServicioMin = 30
	}
	if c.MetaPct < 1 || c.MetaPct > 100 {
		c.MetaPct = 80
	}
	return c
}
