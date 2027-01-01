package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	paho "github.com/eclipse/paho.mqtt.golang"
	mqtt "github.com/mochi-mqtt/server/v2"
	"github.com/mochi-mqtt/server/v2/hooks/auth"
	"github.com/mochi-mqtt/server/v2/listeners"
	"github.com/mochi-mqtt/server/v2/packets"
)

const proxyConfig = `
storage: {path: %q}
mqtt:
  local_port: %d
  ws_port: %d
  upstream: "tcp://127.0.0.1:%d"
  timestamp_mode: v5_property
  topic_alias: true
  zigbee_networks:
    - {base_topic: zigbee2mqtt, id: k7f3q2, name: Halle}
    - {base_topic: zigbee2mqtt-2, id: m4x9a1, name: Büro}
server: {enable: false}
monitor: {interval_s: 1, device: svc-edgeproxy-a1, former_device: svc-edgeproxy, ingest_url: %q, token: test}
`

func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

// upstream startet den Ziel-Broker; received erhält jede Nachricht als „Topic Nutzlast“.
func upstream(t *testing.T) (s *mqtt.Server, port int, received chan string) {
	t.Helper()
	port, received = freePort(t), make(chan string, 100)
	s = mqtt.New(&mqtt.Options{InlineClient: true})
	_ = s.AddHook(new(auth.AllowHook), nil)
	if err := s.AddListener(listeners.NewTCP(listeners.Config{ID: "t", Address: fmt.Sprintf("127.0.0.1:%d", port)})); err != nil {
		t.Fatal(err)
	}
	go func() { _ = s.Serve() }()
	t.Cleanup(func() { _ = s.Close() })
	if err := s.Subscribe("#", 1, func(_ *mqtt.Client, _ packets.Subscription, pk packets.Packet) {
		if !strings.HasPrefix(pk.TopicName, "$SYS/") && !strings.HasSuffix(pk.TopicName, "/set") {
			received <- pk.TopicName + " " + string(pk.Payload)
		}
	}); err != nil {
		t.Fatal(err)
	}
	return s, port, received
}

// startProxy baut und startet den echten Proxy und liefert den Port seines lokalen Brokers.
func startProxy(t *testing.T, upstreamPort int, ingest string) int {
	t.Helper()
	dir, port := t.TempDir(), freePort(t)
	bin, conf := filepath.Join(dir, "proxy"), filepath.Join(dir, "config.yaml")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("Bau: %v\n%s", err, out)
	}
	yaml := fmt.Sprintf(proxyConfig, filepath.Join(dir, "data"), port, freePort(t), upstreamPort, ingest)
	if err := os.WriteFile(conf, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cmd := exec.CommandContext(ctx, bin, "-config", conf)
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = 10 * time.Second
	var log strings.Builder
	cmd.Stdout, cmd.Stderr = &log, &log
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cancel()
		_ = cmd.Wait()
		if t.Failed() {
			t.Log(log.String())
		}
	})
	return port
}

func zigbee(t *testing.T, port int) paho.Client {
	t.Helper()
	c := paho.NewClient(paho.NewClientOptions().AddBroker(fmt.Sprintf("tcp://127.0.0.1:%d", port)).
		SetClientID("z2m").SetConnectRetry(true).SetConnectRetryInterval(50 * time.Millisecond))
	if tok := c.Connect(); !tok.WaitTimeout(10*time.Second) || tok.Error() != nil {
		t.Fatalf("lokaler Broker: %v", tok.Error())
	}
	t.Cleanup(func() { c.Disconnect(50) })
	return c
}

func next(t *testing.T, received chan string, skip string) string {
	t.Helper()
	timeout := time.After(10 * time.Second)
	for {
		select {
		case m := <-received:
			if !strings.HasPrefix(m, skip) {
				return m
			}
		case <-timeout:
			t.Fatal("nichts angekommen")
		}
	}
}

// Der ganze Weg mit dem echten Programm: zwei Netze, ein Gerät, das in beiden Listen steht.
func TestTwoNetworksEndToEnd(t *testing.T) {
	beats := make(chan map[string]any, 100)
	ingest := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		var b struct{ Meta map[string]any }
		_ = json.NewDecoder(r.Body).Decode(&b)
		beats <- b.Meta
	}))
	defer ingest.Close()
	up, upPort, received := upstream(t)
	z2m := zigbee(t, startProxy(t, upPort, ingest.URL))
	pub := func(topic, payload string) {
		t.Helper()
		if tok := z2m.Publish(topic, 1, false, payload); !tok.WaitTimeout(5*time.Second) || tok.Error() != nil {
			t.Fatal(tok.Error())
		}
	}
	commands := make(chan string, 10)
	z2m.Subscribe("+/+/set", 1, func(_ paho.Client, m paho.Message) {
		commands <- m.Topic()
		z2m.Publish(strings.TrimSuffix(m.Topic(), "/set"), 1, false, m.Payload())
	}).WaitTimeout(5 * time.Second)

	list := `[{"ieee_address":"0x01","friendly_name":"flur","type":"Router","definition":{"exposes":[{"property":"state","access":7}]}}]`
	pub("zigbee2mqtt/bridge/state", `{"state":"online"}`)
	pub("zigbee2mqtt/bridge/devices", list)
	pub("zigbee2mqtt-2/flur", `{"state":"OFF"}`) // vor seiner Liste
	pub("zigbee2mqtt-2/bridge/devices", list)
	for _, want := range []string{"zigbee2mqtt@k7f3q2/bridge/devices " + list, `zigbee2mqtt@k7f3q2/bridge/state {"state":"online"}`,
		"zigbee2mqtt@m4x9a1/bridge/devices " + list, `zigbee2mqtt@m4x9a1/flur {"state":"OFF"}`} {
		if got := next(t, received, "cmd/"); got != want {
			t.Errorf("am Upstream %q, want %q", got, want)
		}
	}

	time.Sleep(time.Second) // Befehls-Abo des Proxys
	if err := up.Publish("cmd/zb/4111/0x01/set", []byte(`{"state":"ON","_id":"u1"}`), false, 1); err != nil {
		t.Fatal(err)
	}
	if got := next(t, commands, "-"); got != "zigbee2mqtt-2/flur/set" {
		t.Errorf("Befehl an %q", got)
	}
	if got := next(t, received, "zigbee2mqtt"); !strings.HasPrefix(got, "cmd/zb/4111/0x01/ack") || !strings.Contains(got, `"result":"ok"`) {
		t.Errorf("Quittung %q", got)
	}

	deadline := time.After(10 * time.Second)
	for {
		select {
		case m := <-beats:
			raw, _ := json.Marshal(m["networks"])
			if s := string(raw); strings.Contains(s, `"online":true`) {
				if !strings.Contains(s, `"id":"m4x9a1","name":"Büro"}`) {
					t.Errorf("Netz 2 hat nichts gemeldet und muss unbekannt sein: %s", s)
				}
				if m["svc_formerly"] != "svc-edgeproxy" {
					t.Errorf("früherer Name fehlt: %v", m)
				}
				return
			}
		case <-deadline:
			t.Fatal("kein Lebenszeichen mit Netz 1 online")
		}
	}
}
