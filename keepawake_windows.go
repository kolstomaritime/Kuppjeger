//go:build windows

package main

import "time"

var pSetThreadExecutionState = kernel32.NewProc("SetThreadExecutionState")

const esSystemRequired = 0x00000001

// keepAwake stops Windows from putting the PC to sleep for being idle while a
// category is being collected (unless the user lets it sleep). The screen may
// still turn off. Closing a laptop's lid still puts it to sleep.
func keepAwake(k *KDB) {
	for {
		time.Sleep(30 * time.Second)
		k.mu.Lock()
		busy := (k.Running != "" || k.Jobs[jobRegister].Cat != "") && !k.Set.LetSleep && !k.fromServer()
		k.mu.Unlock()
		if busy {
			pSetThreadExecutionState.Call(esSystemRequired) // resets the sleep timer, like a key press would
		}
	}
}
