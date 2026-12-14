package main

import (
  "os"
  "path/filepath"
  "time"
)

func main() {
  dir := ""
  for i, a := range os.Args {
    if a == "--data-dir" && i+1 < len(os.Args) { dir = os.Args[i+1] }
  }
  if dir != "" { _ = os.MkdirAll(dir, 0755); _ = os.WriteFile(filepath.Join(dir, "marker.txt"), []byte("ok"), 0644) }
  time.Sleep(20 * time.Second)
}
