package konverter

import (
	"os"
	"path/filepath"
	"strings"
)

func defaultOutputPath(composeFile string) string {
	ext := filepath.Ext(composeFile)
	stem := strings.TrimSuffix(composeFile, ext)
	if ext == "" {
		ext = ".yaml"
	}
	return stem + "-k8s" + ext
}

// pathsAlias checks known input/output aliases. Stat failures remain the
// responsibility of the input loader or output writer.
func pathsAlias(inputPath, outputPath string) bool {
	if outputPath == "" {
		return false
	}
	input, err := os.Stat(inputPath)
	if err != nil {
		return false
	}
	output, err := os.Stat(outputPath)
	return err == nil && os.SameFile(input, output)
}
