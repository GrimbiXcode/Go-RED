package examples

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/dto"
	"github.com/GrimbiXcode/Go-RED/internal/engine"
	_ "github.com/GrimbiXcode/Go-RED/internal/packs"
	"github.com/GrimbiXcode/Go-RED/internal/queue"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/GrimbiXcode/Go-RED/internal/state"
)

// toEnter is what an example leaves to the user, per node type.
var toEnter = map[string]map[string]any{
	"http-login":          {"user": "u", "password": "p", "clientId": "c", "clientSecret": "s"},
	"sql-connection":      {"host": "db.example"},
	"influxdb-connection": {"url": "http://db.example:8086", "org": "plant"},
}

func filled(n dto.Node) map[string]any {
	config := map[string]any{}
	for name, value := range n.Config {
		config[name] = value
	}
	for name, value := range toEnter[n.Type] {
		if have, ok := config[name]; !ok || have == "" {
			config[name] = value
		}
	}
	return config
}

// Every example can be inserted: its nodes exist, know all their settings and
// accept them once the user entered what is missing, and its wires lead
// somewhere.
func TestExamples(t *testing.T) {
	reg := registry.GetGlobalRegistry()
	require.NotEmpty(t, All())
	for _, e := range All() {
		t.Run(e.Path, func(t *testing.T) {
			assert.True(t, strings.HasPrefix(e.Path, "Examples/"))
			nodes := map[string]dto.Node{}
			for _, n := range e.Item.Nodes {
				require.NotContains(t, nodes, n.ID)
				nodes[n.ID] = n
			}
			assert.Contains(t, nodes, "note", "says what to enter")
			for _, n := range e.Item.Nodes {
				meta, err := reg.GetMetadata(n.Type)
				if err != nil {
					t.Skipf("%s is not in this build", n.Type)
				}
				assert.NotEmpty(t, n.Name, n.ID)
				config := filled(n)
				assert.Empty(t, meta.ConfigSchema.Validate(config), n.Name)
				for name, value := range n.Config {
					property, ok := meta.ConfigSchema.Properties[name]
					assert.True(t, ok, "%s has no setting %q", n.Type, name)
					if property.Widget == registry.WidgetCredential {
						assert.Empty(t, value, "%s: %s", n.Name, name)
					}
					if property.Widget == registry.WidgetNodeSelect && value != "" {
						assert.Contains(t, property.NodeTypes, nodes[fmt.Sprint(value)].Type, "%s: %s", n.Name, name)
					}
				}
				_, err = reg.InitializeNode(n.Type, config)
				assert.NoError(t, err, n.Name)
			}
			for _, c := range e.Item.Connections {
				from, to := nodes[c.SourceNode], nodes[c.TargetNode]
				source, err := reg.GetMetadata(from.Type)
				require.NoError(t, err, c.ID)
				assert.Contains(t, registry.OutputPortIDs(source, from.Config), c.SourcePort, from.Name)
				target, err := reg.GetMetadata(to.Type)
				require.NoError(t, err, c.ID)
				require.NotEmpty(t, target.Inputs, to.Name)
				assert.Equal(t, target.Inputs[0].ID, c.TargetPort)
			}
		})
	}
	_, ok := Get("Examples/nothing")
	assert.False(t, ok)
}

// inbox takes what arrives at the debug nodes of an example.
type inbox struct {
	mu   sync.Mutex
	seen map[string][]string // by the name of the node, payloads as JSON
}

func (b *inbox) at(name string) []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]string{}, b.seen[name]...)
}

type taker struct {
	box  *inbox
	name string
}

func (n *taker) SetConfig(config map[string]any) error {
	n.name, _ = config["name"].(string)
	return nil
}

func (n *taker) Receive(_ context.Context, msg registry.Msg, _ registry.Output) error {
	what := msg["payload"]
	if failed, ok := msg["error"].(map[string]any); ok {
		what = failed["message"]
	}
	data, err := json.Marshal(what)
	n.box.mu.Lock()
	defer n.box.mu.Unlock()
	n.box.seen[n.name] = append(n.box.seen[n.name], string(data))
	return err
}

var registered sync.Once
var current *inbox

// run deploys an example; base is the address of its server, and its debug
// nodes put their messages in the inbox.
func run(t *testing.T, path, base, tokens string) (e *engine.FlowEngine, box *inbox) {
	t.Helper()
	registered.Do(func() {
		require.NoError(t, registry.GetGlobalRegistry().RegisterFactory("examples taker", func() registry.Node { return &taker{box: current} },
			registry.NodeMetadata{ID: "examples taker", Type: "examples taker", Inputs: []registry.Port{{ID: "input"}}}))
	})
	box = &inbox{seen: map[string][]string{}}
	current = box
	example, ok := Get(path)
	require.True(t, ok)
	flow := engine.NewFlow("f", "F")
	for _, wire := range example.Item.Nodes {
		wire.Config = filled(wire)
		switch wire.Type {
		case "http-client":
			wire.Config["url"] = base
		case "http-login":
			wire.Config["tokenUrl"] = tokens
		case "debug":
			wire.Type, wire.Config = "examples taker", map[string]any{"name": wire.Name}
		}
		flow.Nodes[wire.ID] = dto.NodeFromWire(wire.ID, wire)
	}
	for _, c := range example.Item.Connections {
		flow.Connections = append(flow.Connections, dto.ConnectionFromWire(c))
	}
	data, err := state.OpenDataDir(t.TempDir())
	require.NoError(t, err)
	queues, err := queue.Open(data)
	require.NoError(t, err)
	t.Cleanup(func() { queues.Close() })
	e = engine.NewFlowEngine(engine.EngineConfig{MessageBufferSize: 100, DefaultTimeout: 5 * time.Second, Queues: queues}, registry.GetGlobalRegistry())
	require.NoError(t, e.Start())
	t.Cleanup(func() { e.Stop() })
	require.NoError(t, e.Deploy(flow))
	return e, box
}

// trigger does what the button of an inject node does.
func trigger(t *testing.T, e *engine.FlowEngine, node string) {
	t.Helper()
	flow, err := e.GetFlow("f")
	require.NoError(t, err)
	msg, ok := flow.Nodes[node].Config["payload"].(map[string]any)
	if !ok {
		msg = map[string]any{"payload": ""}
	}
	require.NoError(t, e.InjectMessage("f", node, msg))
}

func answer(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, body)
}

func eventually(t *testing.T, box *inbox, name string, count int) []string {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); len(box.at(name)) < count; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("%s: %v; problems: %v", name, box.at(name), box.at("Problem"))
		}
	}
	return box.at(name)
}

func TestSAP_ProductionOrders(t *testing.T) {
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, password, _ := r.BasicAuth()
		assert.Equal(t, "u p", user+" "+password)
		assert.Equal(t, "/sap/API_PRODUCTION_ORDER_2_SRV/A_ProductionOrder_2", r.URL.Path)
		order := func(id, changed string) string {
			return fmt.Sprintf(`{"ManufacturingOrder":%q,"Material":"FG226","ProductionPlant":"1010","TotalQuantity":"10.500","ProductionUnit":"PC","MfgOrderPlannedStartDate":"/Date(1482192000000)/","MfgOrderPlannedEndDate":null,"LastChangeDateTime":%q}`, id, changed)
		}
		if r.URL.Query().Get("$skiptoken") == "" {
			assert.Equal(t, "ProductionPlant eq '1010' and OrderIsReleased eq 'X'", r.URL.Query().Get("$filter"))
			answer(w, 200, fmt.Sprintf(`{"d":{"results":[%s,%s],"__next":"%s/sap/API_PRODUCTION_ORDER_2_SRV/A_ProductionOrder_2?$skiptoken=2"}}`, order("1", "a"), order("2", "a"), server.URL))
			return
		}
		answer(w, 200, fmt.Sprintf(`{"d":{"results":[%s]}}`, order("3", time.Now().String())))
	}))
	defer server.Close()
	e, box := run(t, "Examples/SAP/Production orders", server.URL+"/sap", "")
	trigger(t, e, "start")
	assert.JSONEq(t, `{"order":"1","material":"FG226","plant":"1010","quantity":10.5,"unit":"PC","start":"2016-12-20","end":null}`, eventually(t, box, "Order", 3)[0])
	trigger(t, e, "start") // only the third one was changed
	assert.Contains(t, eventually(t, box, "Order", 4)[3], `"order":"3"`)
	assert.Empty(t, box.at("Problem"))
}

func TestSAP_ConfirmProduction(t *testing.T) {
	bodies := make(chan string, 10)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			assert.Equal(t, "/sap/API_PROD_ORDER_CONFIRMATION_2_SRV/", r.URL.Path)
			w.Header().Set("X-Csrf-Token", "t")
			http.SetCookie(w, &http.Cookie{Name: "sap-session", Value: "c"})
			return
		}
		assert.Equal(t, "/sap/API_PROD_ORDER_CONFIRMATION_2_SRV/ProdnOrdConf2", r.URL.Path)
		assert.Equal(t, "t", r.Header.Get("X-Csrf-Token"))
		assert.Equal(t, "application/json", r.Header.Get("Content-Type"))
		_, err := r.Cookie("sap-session")
		assert.NoError(t, err)
		body, _ := io.ReadAll(r.Body)
		bodies <- string(body)
		if strings.Contains(string(body), `"OrderID":"9"`) {
			answer(w, 400, `{"error":{"message":{"value":"Order 9 does not exist"}}}`)
			return
		}
		answer(w, 201, `{"d":{"ConfirmationGroup":"207"}}`)
	}))
	defer server.Close()
	e, box := run(t, "Examples/SAP/Confirm production", server.URL+"/sap", "")
	trigger(t, e, "example")
	assert.Contains(t, eventually(t, box, "Stored in SAP", 1)[0], "207")
	var sent map[string]any
	require.NoError(t, json.Unmarshal([]byte(<-bodies), &sent))
	assert.Regexp(t, `^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-a[0-9a-f]{3}-[0-9a-f]{12}$`, sent["ExternalSystemConfirmation"])
	delete(sent, "ExternalSystemConfirmation")
	assert.Equal(t, map[string]any{"OrderID": "1000020", "Sequence": "0", "OrderOperation": "0010", "ConfirmationYieldQuantity": "5", "ConfirmationScrapQuantity": "0", "ConfirmationUnit": "PC", "IsFinalConfirmation": false}, sent)

	// What SAP refuses does not hold up the next one.
	require.NoError(t, e.InjectMessage("f", "build", map[string]any{"payload": map[string]any{"order": 9, "operation": 10, "yield": 1, "unit": "PC"}}))
	require.NoError(t, e.InjectMessage("f", "build", map[string]any{"payload": map[string]any{"order": 10, "operation": 10, "yield": 1, "unit": "PC"}}))
	eventually(t, box, "Stored in SAP", 2)
	assert.Contains(t, eventually(t, box, "Problem", 1)[0], "400")
}

// central is Business Central with its login.
func central(t *testing.T, handle http.HandlerFunc) *httptest.Server {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/token" {
			assert.NoError(t, r.ParseForm())
			assert.Equal(t, "client_credentials c s https://api.businesscentral.dynamics.com/.default", strings.Join([]string{r.Form.Get("grant_type"), r.Form.Get("client_id"), r.Form.Get("client_secret"), r.Form.Get("scope")}, " "))
			answer(w, 200, `{"access_token":"at","token_type":"Bearer","expires_in":3600}`)
			return
		}
		assert.Equal(t, "Bearer at", r.Header.Get("Authorization"))
		handle(w, r)
	}))
	t.Cleanup(server.Close)
	return server
}

func TestBusinessCentral_SalesOrders(t *testing.T) {
	filters := make(chan string, 10)
	var server *httptest.Server
	server = central(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/v2/companies(1)/salesOrders", r.URL.Path)
		assert.Equal(t, "salesOrderLines", r.URL.Query().Get("$expand"))
		order := `{"number":"%s","customerNumber":"10000","orderDate":"2026-12-01","requestedDeliveryDate":"2026-12-24","status":"Open","lastModifiedDateTime":"2026-12-0%sT08:00:00.123Z","salesOrderLines":[{"lineType":"Item","lineObjectNumber":"1996-S","description":"Board","quantity":2,"unitOfMeasureCode":"PCS"},{"lineType":"Comment"}]}`
		switch {
		case r.URL.Query().Get("$skiptoken") != "":
			answer(w, 200, fmt.Sprintf(`{"value":[`+order+`]}`, "102", "2"))
		case len(filters) == 0:
			filters <- r.URL.Query().Get("$filter")
			answer(w, 200, fmt.Sprintf(`{"value":[`+order+`],"@odata.nextLink":"%s"}`, "101", "1", server.URL+"/v2/companies(1)/salesOrders?$expand=salesOrderLines&$skiptoken=x"))
		default:
			filters <- r.URL.Query().Get("$filter")
			answer(w, 200, `{"value":[]}`)
		}
	})
	e, box := run(t, "Examples/Business Central/Sales orders", server.URL+"/v2/companies(1)", server.URL+"/token")
	trigger(t, e, "start")
	got := eventually(t, box, "Order", 2)
	assert.JSONEq(t, `{"order":"101","customer":"10000","date":"2026-12-01","delivery":"2026-12-24","status":"Open","lines":[{"item":"1996-S","description":"Board","quantity":2,"unit":"PCS"}]}`, got[0])
	assert.Contains(t, got[1], "102")
	trigger(t, e, "start")
	require.Eventually(t, func() bool { return len(filters) == 2 }, 5*time.Second, 5*time.Millisecond)
	assert.Regexp(t, `^lastModifiedDateTime gt \d{4}-\d\d-\d\dT[\d:.]+Z$`, <-filters)
	assert.Equal(t, "lastModifiedDateTime gt 2026-12-02T08:00:00.123Z", <-filters)
	assert.Empty(t, box.at("Problem"))
}

func TestBusinessCentral_CreateASalesOrder(t *testing.T) {
	requests := make(chan string, 10)
	server := central(t, func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		requests <- r.Method + " " + r.URL.Path + " " + string(body)
		answer(w, 201, `{"id":"o-1","number":"101005"}`)
	})
	e, box := run(t, "Examples/Business Central/Create a sales order", server.URL+"/v2/companies(1)", server.URL+"/token")
	trigger(t, e, "example")
	eventually(t, box, "Line", 1)
	assert.Equal(t, `POST /v2/companies(1)/salesOrders {"customerNumber":"10000","externalDocumentNumber":"WEB-1"}`, <-requests)
	assert.Equal(t, `POST /v2/companies(1)/salesOrders(o-1)/salesOrderLines {"lineObjectNumber":"1996-S","lineType":"Item","quantity":2}`, <-requests)
	require.NoError(t, e.InjectMessage("f", "head", map[string]any{"payload": map[string]any{"customer": "10000"}}))
	assert.Contains(t, eventually(t, box, "Problem", 1)[0], "customer and lines are needed")
}
