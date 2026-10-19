package source

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"reflect"
	"strings"
	"unicode"
	"unicode/utf8"
)

const pictureConfigLimit = 1 << 20

// ReadSetupPictureConfig reads one coherent catalogue from inventoryd's
// original config path. The original root and all settings except the
// three catalogue fields stay fixed. Other configurations use LoadConfig.
func ReadSetupPictureConfig(ctx context.Context, file string, original Config) (Config, error) {
	if !setupPictureConfig(original) {
		return Config{}, errors.New("invalid picture store configuration selection")
	}
	raw, err := readPictureConfig(ctx, file)
	if err != nil {
		return Config{}, err
	}
	if !utf8.Valid(raw) || !uniquePictureConfigJSON(raw) {
		return Config{}, errors.New("invalid picture store configuration JSON")
	}
	config, err := decodeConfig(raw)
	if err != nil {
		return Config{}, err
	}
	if !setupPictureConfig(config) || !reflect.DeepEqual(pictureConfigShape(config), pictureConfigShape(original)) {
		return Config{}, errors.New("picture store configuration scope changed")
	}
	root := config.ExtraRoots[0]
	if err := validateSetupInventoryRoot(SetupInventoryRoot{Store: root.Store, Path: root.Path,
		ExpectedFileKey: root.ExpectedFileKey, Files: root.Files, Models: root.Models}); err != nil {
		return Config{}, err
	}
	return config, nil
}

// readPictureConfig accepts one complete regular file. The open shares
// writes and replacements. A changed pathname or file stamp invalidates
// that observation, allowing the following one to read the finished file.
func readPictureConfig(ctx context.Context, file string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	f, err := openPictureConfig(file)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	before, err := f.Stat()
	if err != nil || !before.Mode().IsRegular() {
		return nil, errors.New("invalid picture store configuration file")
	}
	if before.Size() > pictureConfigLimit {
		return nil, errors.New("picture store configuration exceeds its read limit")
	}
	raw, err := io.ReadAll(io.LimitReader(f, pictureConfigLimit))
	if err != nil {
		return nil, err
	}
	after, err := os.Stat(file)
	if err != nil || !os.SameFile(before, after) || int64(len(raw)) != before.Size() ||
		after.Size() != before.Size() || !after.ModTime().Equal(before.ModTime()) {
		return nil, errors.New("picture store configuration changed during the read")
	}
	return raw, ctx.Err()
}

func setupPictureConfig(config Config) bool {
	return len(config.ExtraRoots) == 1 && config.ExtraRoots[0].Store == SetupPictureStore
}

func pictureConfigShape(config Config) Config {
	root := config.ExtraRoots[0]
	root.ExpectedFileKey, root.Files, root.Models = "", nil, nil
	config.ExtraRoots = []ExtraRoot{root}
	return config
}

// The operator config decoder accepts case-insensitive keys, so both
// duplicate spellings and aliases are ambiguous in the complete read.
func uniquePictureConfigJSON(raw []byte) bool {
	dec := json.NewDecoder(bytes.NewReader(raw))
	if !uniquePictureConfigValue(dec) {
		return false
	}
	_, err := dec.Token()
	return err == io.EOF
}

func uniquePictureConfigValue(dec *json.Decoder) bool {
	value, err := dec.Token()
	if err != nil {
		return false
	}
	switch value {
	case json.Delim('{'):
		seen := make(map[string]bool)
		for dec.More() {
			token, err := dec.Token()
			key, ok := token.(string)
			key = strings.Map(foldPictureConfigNameRune, key)
			if err != nil || !ok || seen[key] || !uniquePictureConfigValue(dec) {
				return false
			}
			seen[key] = true
		}
	case json.Delim('['):
		for dec.More() {
			if !uniquePictureConfigValue(dec) {
				return false
			}
		}
	default:
		return true
	}
	_, err = dec.Token()
	return err == nil
}

// foldPictureConfigNameRune selects the smallest member of the simple
// case-folding cycle, as encoding/json does when matching field names.
func foldPictureConfigNameRune(r rune) rune {
	for {
		next := unicode.SimpleFold(r)
		if next <= r {
			return next
		}
		r = next
	}
}
