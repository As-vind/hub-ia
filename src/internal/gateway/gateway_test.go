package gateway

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestGuard(t *testing.T) {
	h := guard(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {}))
	for _, c := range []struct {
		host, origin string
		code         int
	}{
		{"localhost:11434", "", 200},
		{"127.0.0.1:11434", "http://localhost:3000", 200},
		{"[::1]:11434", "", 200},
		{"192.168.1.5:11434", "http://192.168.1.5:11434", 200},
		{"127.0.0.1:11434", "app://obsidian.md", 200},
		{"rebind.example:11434", "", 403},
		{"127.0.0.1:11434", "https://site.example", 403},
		{"127.0.0.1:11434", "null", 403},
		{"127.0.0.1:11434", "http://localhost.site.example", 403},
	} {
		r := httptest.NewRequest("GET", "/", nil)
		r.Host = c.host
		if c.origin != "" {
			r.Header.Set("Origin", c.origin)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != c.code {
			t.Errorf("%+v : %d", c, w.Code)
		}
	}
}

func TestToOpenAI(t *testing.T) {
	var q ollamaRequest
	err := json.Unmarshal([]byte(`{"think":false,"format":"json","options":{"num_predict":-1,"top_k":5,"num_ctx":1},"messages":[
		{"role":"user","content":"météo ?","images":["iVBORw0KGgo="]},
		{"role":"assistant","content":"","tool_calls":[{"function":{"name":"meteo","arguments":{"ville":"Lyon"}}}]},
		{"role":"tool","tool_name":"meteo","content":"12"}]}`), &q)
	if err != nil {
		t.Fatal(err)
	}
	b, err := q.toOpenAI()
	if err != nil {
		t.Fatal(err)
	}
	out, _ := json.Marshal(b)
	for _, want := range []string{`"arguments":"{\"ville\":\"Lyon\"}"`, `"tool_call_id":"call_1_0"`, `data:image/png;base64,`, `"enable_thinking":false`, `"json_object"`, `"top_k":5`} {
		if !strings.Contains(string(out), want) {
			t.Errorf("%s absent de %s", want, out)
		}
	}
	if b["max_tokens"] != nil || b["num_ctx"] != nil {
		t.Error("num_predict -1 et num_ctx ne doivent pas être transmis")
	}
}

func TestReadStream(t *testing.T) {
	var got []delta
	res := &result{reason: "stop"}
	err := res.read(strings.NewReader(`: commentaire
data: {"choices":[{"delta":{"reasoning_content":"hum"}}]}
data: {"choices":[{"delta":{"content":"ok"}}]}
data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"x","function":{"name":"meteo","arguments":"{\"vil"}}]}}]}
data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"le\":1}"}}]},"finish_reason":"tool_calls"}]}
data: {"choices":[],"usage":{"prompt_tokens":3,"completion_tokens":9}}
data: [DONE]
`), func(d delta) { got = append(got, d) })
	if err != nil || len(got) != 3 || res.thinking != "hum" || res.content != "ok" || res.tokens != 9 || res.reason != "stop" {
		t.Fatalf("%v %+v %+v", err, got, res)
	}
	if c := got[2].tools[0]; c.Function.Name != "meteo" || string(c.Function.Arguments) != `{"ville":1}` {
		t.Fatalf("%+v", c)
	}
	for _, cut := range []string{`data: {"choices":[{"delta":{"content":"a"}}]}`, `data: {"error":{"message":"plus de mémoire"}}`} {
		if (&result{}).read(strings.NewReader(cut+"\n"), nil) == nil {
			t.Errorf("réponse coupée acceptée : %s", cut)
		}
	}
}
