package endpoint

import (
	"sync"
	"testing"
)

func TestViperConcurrent(t *testing.T) {
	ep, err := Parse("x", map[string]any{"protocol": "ews", "Host": "h", "Port": 443, "nested": map[string]any{"A": 1}}, func(string) (string, bool) { return "", false })
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if v := ep.Viper(); v.GetString("host") != "h" || v.GetInt("port") != 443 {
				t.Error("settings lost")
			}
		}()
	}
	wg.Wait()
	if _, ok := ep.Settings["nested"].(map[string]any)["A"]; !ok {
		t.Error("Viper changed the endpoint's own settings")
	}
}
