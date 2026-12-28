//go:build ios

package main

/*
#include <stdlib.h>
*/
import "C"

import (
	"encoding/json"
	"errors"
	"sync"
	"unsafe"
)

var (
	capiMu sync.Mutex
	active *Engine
)

func currentEngine() *Engine {
	capiMu.Lock()
	defer capiMu.Unlock()
	return active
}

func okValue(value any) *C.char {
	data, err := json.Marshal(map[string]any{"ok": true, "value": value})
	if err != nil {
		return errorJSON(errors.New("encode response"))
	}
	return C.CString(string(data))
}

func okEmpty() *C.char {
	return C.CString(`{"ok":true}`)
}

func errorJSON(err error) *C.char {
	if err == nil {
		err = errors.New("unknown error")
	}
	data, _ := json.Marshal(map[string]any{"ok": false, "error": err.Error()})
	return C.CString(string(data))
}

func cString(value *C.char) string {
	if value == nil {
		return ""
	}
	return C.GoString(value)
}

//export ltmesh_engine_new
func ltmesh_engine_new(configPath, identityPath, name *C.char) *C.char {
	capiMu.Lock()
	defer capiMu.Unlock()
	if active != nil {
		return errorJSON(errors.New("iOS engine already initialized"))
	}
	e, err := New(Options{
		ConfigPath:   cString(configPath),
		IdentityPath: cString(identityPath),
		Name:         cString(name),
	})
	if err != nil {
		return errorJSON(err)
	}
	active = e
	return okValue(e.ExportPublicKey())
}

//export ltmesh_engine_free
func ltmesh_engine_free() *C.char {
	capiMu.Lock()
	e := active
	active = nil
	capiMu.Unlock()
	if e != nil {
		if err := e.Stop(); err != nil {
			return errorJSON(err)
		}
	}
	return okEmpty()
}

//export ltmesh_engine_load_config
func ltmesh_engine_load_config() *C.char {
	e := currentEngine()
	if e == nil {
		return errorJSON(errors.New("iOS engine is not initialized"))
	}
	value, err := e.LoadConfig()
	if err != nil {
		return errorJSON(err)
	}
	return okValue(value)
}

//export ltmesh_engine_export_public_key
func ltmesh_engine_export_public_key() *C.char {
	e := currentEngine()
	if e == nil {
		return errorJSON(errors.New("iOS engine is not initialized"))
	}
	return okValue(e.ExportPublicKey())
}

//export ltmesh_engine_validate_config
func ltmesh_engine_validate_config(configJSON *C.char) *C.char {
	e := currentEngine()
	if e == nil {
		return errorJSON(errors.New("iOS engine is not initialized"))
	}
	value, err := e.ValidateConfig(cString(configJSON))
	if err != nil {
		return errorJSON(err)
	}
	return okValue(value)
}

//export ltmesh_engine_save_config
func ltmesh_engine_save_config(configJSON *C.char) *C.char {
	e := currentEngine()
	if e == nil {
		return errorJSON(errors.New("iOS engine is not initialized"))
	}
	if err := e.SaveConfig(cString(configJSON)); err != nil {
		return errorJSON(err)
	}
	return okEmpty()
}

//export ltmesh_engine_control_acquire_config
func ltmesh_engine_control_acquire_config(configJSON *C.char) *C.char {
	e := currentEngine()
	if e == nil {
		return errorJSON(errors.New("iOS engine is not initialized"))
	}
	value, err := e.ControlAcquireConfig(cString(configJSON))
	if err != nil {
		return errorJSON(err)
	}
	return okValue(value)
}

//export ltmesh_engine_prepare_vpn
func ltmesh_engine_prepare_vpn(effectiveJSON *C.char) *C.char {
	e := currentEngine()
	if e == nil {
		return errorJSON(errors.New("iOS engine is not initialized"))
	}
	value, err := e.PrepareVPN(cString(effectiveJSON))
	if err != nil {
		return errorJSON(err)
	}
	return okValue(value)
}

//export ltmesh_engine_start_with_fd
func ltmesh_engine_start_with_fd(effectiveJSON *C.char, fd C.int) *C.char {
	e := currentEngine()
	if e == nil {
		if fd >= 0 {
			closeIOSFD(int(fd))
		}
		return errorJSON(errors.New("iOS engine is not initialized"))
	}
	if err := e.StartWithFD(cString(effectiveJSON), int(fd)); err != nil {
		return errorJSON(err)
	}
	return okEmpty()
}

//export ltmesh_engine_stop
func ltmesh_engine_stop() *C.char {
	e := currentEngine()
	if e == nil {
		return okEmpty()
	}
	if err := e.Stop(); err != nil {
		return errorJSON(err)
	}
	return okEmpty()
}

//export ltmesh_engine_state
func ltmesh_engine_state() *C.char {
	e := currentEngine()
	if e == nil {
		return errorJSON(errors.New("iOS engine is not initialized"))
	}
	return okValue(e.State())
}

//export ltmesh_engine_error_message
func ltmesh_engine_error_message() *C.char {
	e := currentEngine()
	if e == nil {
		return errorJSON(errors.New("iOS engine is not initialized"))
	}
	return okValue(e.ErrorMessage())
}

//export ltmesh_engine_status_json
func ltmesh_engine_status_json() *C.char {
	e := currentEngine()
	if e == nil {
		return C.CString(`{"state":"error","error":"iOS engine is not initialized"}`)
	}
	return C.CString(e.StatusJSON())
}

//export ltmesh_engine_logs_json
func ltmesh_engine_logs_json(limit C.int) *C.char {
	e := currentEngine()
	if e == nil {
		return C.CString(`{"entries":[]}`)
	}
	return C.CString(e.LogsJSON(int(limit)))
}

//export ltmesh_free_string
func ltmesh_free_string(value *C.char) {
	if value != nil {
		C.free(unsafe.Pointer(value))
	}
}

func main() {}

//export ltmesh_engine_restart_requested
func ltmesh_engine_restart_requested() *C.char {
	e := currentEngine()
	if e == nil {
		return errorJSON(errors.New("iOS engine is not initialized"))
	}
	return okValue(e.RestartRequested())
}

//export ltmesh_engine_restart_with_fd
func ltmesh_engine_restart_with_fd(fd C.int) *C.char {
	e := currentEngine()
	if e == nil {
		return errorJSON(errors.New("iOS engine is not initialized"))
	}
	if err := e.RestartWithFD(int(fd)); err != nil {
		return errorJSON(err)
	}
	return okEmpty()
}
