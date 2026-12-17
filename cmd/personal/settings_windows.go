package main

import (
	"encoding/json"
	"errors"
	"os"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const internetSettings = "Software\\Microsoft\\Windows\\CurrentVersion\\Internet Settings"
const localBypass = "<local>;localhost;127.*;[::1]"

type previous struct {
	Enabled        *uint32
	Server, Bypass *string
}

func notify() {
	proc := windows.NewLazySystemDLL("wininet.dll").NewProc("InternetSetOptionW")
	proc.Call(0, 39, 0, 0) // INTERNET_OPTION_SETTINGS_CHANGED
	proc.Call(0, 37, 0, 0) // INTERNET_OPTION_REFRESH
}

func readString(k registry.Key, name string) (*string, error) {
	value, _, err := k.GetStringValue(name)
	if errors.Is(err, registry.ErrNotExist) {
		return nil, nil
	}
	return &value, err
}

func enableSettings(backup string) error {
	k, err := registry.OpenKey(registry.CURRENT_USER, internetSettings, registry.QUERY_VALUE|registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	var saved previous
	enabled, _, err := k.GetIntegerValue("ProxyEnable")
	if err == nil {
		if enabled != 0 {
			return errors.New("an existing Windows proxy is active. Stop it before enabling this proxy")
		}
		saved.Enabled = new(uint32)
	} else if !errors.Is(err, registry.ErrNotExist) {
		return err
	}
	if pac, err := readString(k, "AutoConfigURL"); err != nil || (pac != nil && *pac != "") {
		return errors.New("cannot replace an existing automatic proxy configuration")
	}
	if saved.Server, err = readString(k, "ProxyServer"); err != nil {
		return err
	}
	if saved.Bypass, err = readString(k, "ProxyOverride"); err != nil {
		return err
	}
	data, err := json.Marshal(saved)
	if err != nil {
		return err
	}
	if err = createFile(backup, data); err != nil {
		return errors.New("cannot save settings. If a previous run was interrupted use -restore")
	}
	if err = k.SetStringValue("ProxyServer", address); err == nil {
		if err = k.SetStringValue("ProxyOverride", localBypass); err == nil {
			err = k.SetDWordValue("ProxyEnable", 1)
		}
	}
	if err != nil {
		return errors.Join(err, restoreSettings(backup))
	}
	notify()
	return nil
}

func restoreSettings(backup string) error {
	data, err := os.ReadFile(backup)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	var saved previous
	if err = json.Unmarshal(data, &saved); err != nil {
		return err
	}
	k, err := registry.OpenKey(registry.CURRENT_USER, internetSettings, registry.QUERY_VALUE|registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	current, err := readString(k, "ProxyServer")
	if err != nil {
		return err
	}
	if current == nil || *current != address {
		return errors.New("Windows proxy has changed. Left it untouched")
	}
	remove := func(name string) error {
		err := k.DeleteValue(name)
		if errors.Is(err, registry.ErrNotExist) {
			return nil
		}
		return err
	}
	if saved.Enabled == nil {
		err = remove("ProxyEnable")
	} else {
		err = k.SetDWordValue("ProxyEnable", *saved.Enabled)
	}
	if err != nil {
		return err
	}
	defer notify()
	for _, item := range []struct {
		name  string
		value *string
	}{{"ProxyOverride", saved.Bypass}, {"ProxyServer", saved.Server}} {
		if item.value == nil {
			err = remove(item.name)
		} else {
			err = k.SetStringValue(item.name, *item.value)
		}
		if err != nil {
			return err
		}
	}
	return os.Remove(backup)
}
