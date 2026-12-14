package main

import (
  "fmt"
  "os"
  "talon/internal/config"
)

func main() {
  if len(os.Args) > 1 && os.Args[1] == "probe" {
    dir := os.Args[2]
    if err := config.SaveNode(dir, config.Values{Hub: "ws://x/hub", Token: "tln_p_test", Name: "n"}); err != nil {
      fmt.Fprintln(os.Stderr, err)
      os.Exit(1)
    }
    fmt.Println("ok")
  }
}
