package main

import (
	"encoding/json"
	"fmt"
	"os"

	"talon/internal/ui"
)

func main() {
	dir := `C:\Programs\talon`
	if len(os.Args) > 1 {
		dir = os.Args[1]
	}
	c := ui.NewCore(dir)

	fmt.Println("=== GetStartup ===")
	printJSON(c.GetStartup())

	fmt.Println("\n=== GetCuaStatus ===")
	printJSON(c.GetCuaStatus())
}

func printJSON(v any) {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
}
