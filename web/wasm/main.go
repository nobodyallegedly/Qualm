//go:build js && wasm

// Command wasm is the web wallet's engine: keys, addresses, transactions and
// claims, compiled from the same Go packages the node runs, so the browser
// encodes and signs exactly as validators check. It installs globalThis.qualm,
// whose functions take and return JSON strings; a failure is {"error": "…"}.
package main

import (
	"encoding/json"
	"syscall/js"
)

func main() {
	api := js.Global().Get("Object").New()
	for name, f := range funcs {
		f := f
		api.Set(name, js.FuncOf(func(_ js.Value, args []js.Value) any {
			strs := make([]string, len(args))
			for i, a := range args {
				strs[i] = a.String()
			}
			out, err := f(strs)
			if err != nil {
				out = map[string]string{"error": err.Error()}
			}
			b, _ := json.Marshal(out)
			return string(b)
		}))
	}
	js.Global().Set("qualm", api)
	if cb := js.Global().Get("qualmReady"); cb.Type() == js.TypeFunction {
		cb.Invoke()
	}
	select {}
}
