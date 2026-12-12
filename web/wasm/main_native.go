//go:build !(js && wasm)

package main

// The wallet engine only runs in a browser; natively there is nothing to do.
func main() {}
