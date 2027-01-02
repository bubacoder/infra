package labctl

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"reflect"
	"strings"
)

const stateRecordLimit = 1024 * 1024

// strictStateJSON rejects unknown, duplicate and incorrectly cased fields.
func strictStateJSON(data []byte, output any) error {
	scan := json.NewDecoder(bytes.NewReader(data))
	if err := uniqueStateJSON(scan, reflect.TypeOf(output)); err != nil {
		return errors.New("invalid, duplicate, or incorrectly cased JSON fields")
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(output); err != nil {
		return errors.New("invalid JSON schema")
	}
	var extra any
	if decoder.Decode(&extra) != io.EOF {
		return errors.New("expected one JSON value")
	}
	return nil
}

func uniqueStateJSON(decoder *json.Decoder, typ reflect.Type) error {
	for typ != nil && typ.Kind() == reflect.Pointer {
		typ = typ.Elem()
	}
	token, err := decoder.Token()
	if err != nil {
		return err
	}
	delim, container := token.(json.Delim)
	if !container {
		return nil
	}
	if delim != '{' && delim != '[' {
		return errors.New("invalid JSON delimiter")
	}
	keys := map[string]bool{}
	for decoder.More() {
		var child reflect.Type
		if delim == '{' {
			key, err := decoder.Token()
			if err != nil {
				return err
			}
			name, ok := key.(string)
			if !ok || keys[name] {
				return errors.New("duplicate JSON field")
			}
			keys[name] = true
			if typ != nil && typ.Kind() == reflect.Struct {
				for i := 0; i < typ.NumField(); i++ {
					field := typ.Field(i)
					if !field.IsExported() {
						continue
					}
					fieldName := strings.Split(field.Tag.Get("json"), ",")[0]
					if fieldName == "" {
						fieldName = field.Name
					}
					if fieldName != "-" && fieldName == name {
						child = field.Type
						break
					}
				}
				if child == nil {
					return errors.New("unknown JSON field")
				}
			} else if typ != nil && typ.Kind() == reflect.Map {
				child = typ.Elem()
			}
		} else if typ != nil && (typ.Kind() == reflect.Slice || typ.Kind() == reflect.Array) {
			child = typ.Elem()
		}
		if err := uniqueStateJSON(decoder, child); err != nil {
			return err
		}
	}
	_, err = decoder.Token()
	return err
}
