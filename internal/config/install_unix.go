//go:build !windows

package config

func lookupToolFile(path string) (string, error) {
	return lookPath(path)
}

func runnableTool(_ string, path string) (string, error) {
	return path, nil
}
