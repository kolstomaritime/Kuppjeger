//go:build !windows

package main

import "fmt"

func main() { fmt.Println("Kuppjeger is a Windows program. Build with GOOS=windows.") }
