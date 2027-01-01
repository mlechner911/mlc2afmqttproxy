package config

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"
)

// defaultZigbeeBase ist das Basis-Topic von zigbee2mqtt ab Werk.
const defaultZigbeeBase = "zigbee2mqtt"

// NetworkConf ist ein Zigbee-Netz: ein zigbee2mqtt mit eigenem Funkmodul und eigenem Basis-Topic.
type NetworkConf struct {
	// BaseTopic ist das Basis-Topic am lokalen Broker (z2m: mqtt.base_topic).
	BaseTopic string `yaml:"base_topic"`
	// ID ist die feste Kennung des Netzes am Upstream: Aus <base_topic>/… wird
	// zigbee2mqtt@<id>/…. Sie gehört zum Netz, nicht zum Rechner. Nur beim ersten Netz darf sie
	// fehlen; seine Topics bleiben dann unverändert.
	ID string `yaml:"id"`
	// Name ist die Bezeichnung für Menschen (Oberfläche, Heartbeat).
	Name string `yaml:"name"`
}

// UpstreamBase ist das Basis-Topic des Netzes am Upstream.
func (n NetworkConf) UpstreamBase() string {
	if n.ID == "" {
		return n.BaseTopic
	}
	return defaultZigbeeBase + "@" + n.ID
}

// networkID: Die Kennung wird Teil von Topics und Dateinamen.
var networkID = regexp.MustCompile(`^[a-z0-9]{4,16}$`)

// maxNetworkName begrenzt den Namen (Zeichen).
const maxNetworkName = 60

// Networks liefert die Zigbee-Netze, mindestens eines. Ohne mqtt.zigbee_networks ist es das Netz
// aus mqtt.zigbee_base_topic ohne Kennung.
func (c *Config) Networks() []NetworkConf {
	if len(c.MQTT.ZigbeeNetworks) > 0 {
		return c.MQTT.ZigbeeNetworks
	}
	base := strings.TrimSuffix(c.MQTT.ZigbeeBaseTopic, "/")
	if base == "" {
		base = defaultZigbeeBase
	}
	return []NetworkConf{{BaseTopic: base}}
}

// NetworksConfigured meldet, ob die Netze ausdrücklich eingetragen sind.
func (c *Config) NetworksConfigured() bool { return len(c.MQTT.ZigbeeNetworks) > 0 }

// validateNetworks prüft mqtt.zigbee_networks. Was Netze vermischen würde, verhindert den Start.
func validateNetworks(cfg *Config) error {
	nets := cfg.MQTT.ZigbeeNetworks
	if len(nets) == 0 {
		return nil
	}
	if cfg.MQTT.ZigbeeBaseTopic != "" {
		return errors.New("mqtt.zigbee_base_topic und mqtt.zigbee_networks schließen sich aus: das Basis-Topic beim Netz eintragen")
	}
	if cfg.MQTT.TopicRewrite != nil {
		return errors.New("mqtt.topic_rewrite und mqtt.zigbee_networks schließen sich aus: beide schreiben dieselben Topics um")
	}
	for i := range nets {
		nets[i].BaseTopic = strings.TrimSuffix(nets[i].BaseTopic, "/")
		if err := checkNetwork(i, nets[i], nets[:i]); err != nil {
			return fmt.Errorf("mqtt.zigbee_networks[%d]: %w", i, err)
		}
	}
	if len(nets) > 1 && cfg.Mode == "http" {
		return errors.New("mode http überträgt nicht, aus welchem Zigbee-Netz ein Wert stammt: mehrere Netze nur mit mode mqtt")
	}
	return checkRouteNetworks(cfg)
}

func checkNetwork(i int, n NetworkConf, before []NetworkConf) error {
	switch {
	case n.BaseTopic == "" || strings.ContainsAny(n.BaseTopic, "#+@ "):
		return fmt.Errorf("base_topic %q ist leer oder enthält #, +, @ oder Leerzeichen", n.BaseTopic)
	case n.ID == "" && i > 0:
		return errors.New("id fehlt (nur das erste Netz darf ohne sein)")
	case n.ID != "" && !networkID.MatchString(n.ID):
		return fmt.Errorf("id %q: 4 bis 16 Zeichen aus a-z und 0-9", n.ID)
	case utf8.RuneCountInString(n.Name) > maxNetworkName:
		return fmt.Errorf("name ist länger als %d Zeichen", maxNetworkName)
	}
	for _, o := range before {
		if n.ID == o.ID {
			return fmt.Errorf("id %q gibt es schon", n.ID)
		}
		a, b := n.BaseTopic+"/", o.BaseTopic+"/"
		if strings.HasPrefix(a, b) || strings.HasPrefix(b, a) {
			return fmt.Errorf("base_topic %q überschneidet sich mit %q", n.BaseTopic, o.BaseTopic)
		}
	}
	return nil
}

// checkRouteNetworks: Eine Route nennt mit base_topic ein eingetragenes Netz oder gilt für alle.
func checkRouteNetworks(cfg *Config) error {
	nets := cfg.MQTT.ZigbeeNetworks
	for i := range cfg.Routes {
		r := &cfg.Routes[i]
		if r.Mode == "http" && len(nets) > 1 {
			return fmt.Errorf("routes[%s]: mode http überträgt nicht, aus welchem Zigbee-Netz ein Wert stammt: mehrere Netze nur mit mode mqtt", r.Name)
		}
		r.BaseTopic = strings.TrimSuffix(r.BaseTopic, "/")
		known := r.BaseTopic == ""
		for _, n := range nets {
			known = known || n.BaseTopic == r.BaseTopic
		}
		if !known {
			return fmt.Errorf("routes[%s]: base_topic %q steht nicht in mqtt.zigbee_networks", r.Name, r.BaseTopic)
		}
	}
	return nil
}
