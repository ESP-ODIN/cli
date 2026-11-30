package internal

import (
	"encoding/json"
	"os"
	"path/filepath"
)

func getKeysPath() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".odin", "keys.json")
}

func LoadKeys() map[string]string {
	data, err := os.ReadFile(getKeysPath())
	if err != nil {
		return make(map[string]string)
	}
	var keys map[string]string
	_ = json.Unmarshal(data, &keys) // fichier corrompu = aucune clé
	return keys
}

func SaveKeys(keys map[string]string) error {
	path := getKeysPath()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(keys, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0600)
}
