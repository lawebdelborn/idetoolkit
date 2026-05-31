// Package yaml defines the PropertyData model and read/write helpers for the
// per-property YAML file (`{ref}.yaml`) used by IdealistaToolkit.
//
// The shape mirrors the example file shipped with the kit (109751095.yaml).
// Encoding rules (BRIEFING.md):
//   - UTF-8.
//   - 2-space indentation.
//   - Multi-line strings use the literal block style "|" so newlines are
//     preserved exactly.
//   - Empty fields are NOT written (`omitempty`).
package yaml

import (
	"bytes"
	"errors"
	"fmt"
	"os"

	yamlv3 "gopkg.in/yaml.v3"
)

// PropertyData is the canonical Go model for a single Idealista listing.
// Field order in the YAML output follows the example in the kit.
type PropertyData struct {
	// Metadata
	Ref           string `yaml:"ref"`
	URL           string `yaml:"url"`
	FechaDescarga string `yaml:"fecha_descarga"`

	// Header block.
	Cabecera Cabecera `yaml:"cabecera"`

	// Characteristics: only fields that have a value are written. The map
	// preserves the order of insertion thanks to the yaml.v3 mapping node we
	// build in Marshal/Unmarshal helpers.
	Caracteristicas map[string]string `yaml:"caracteristicas,omitempty"`

	// Free-form description; newlines are preserved by using the "|" literal
	// block scalar in the encoder hook (forceLiteralBlock).
	Descripcion string `yaml:"descripcion,omitempty"`

	// Customisable section labels rendered as the top-slot small-caps label
	// on each PDF page (Sprint C, Nordic minimalist style). Owner spec
	// 24-05-2026: every page has a reserved top label slot; these strings
	// fill it. Empty = the slot is reserved but renders blank (used for
	// continuation gallery pages — owner doesn't set them, the generator
	// just emits an empty slot row of the same height).
	TituloDescripcion string `yaml:"titulo_descripcion,omitempty"`
	TituloGaleria     string `yaml:"titulo_galeria,omitempty"`
	TituloNotas       string `yaml:"titulo_notas,omitempty"`

	NotasFinales string `yaml:"notas_finales,omitempty"`

	// Local image paths after download — never serialised to YAML.
	Imagenes []string `yaml:"-"`

	// CaracteristicasOrder lets the writer emit `caracteristicas` keys in a
	// deterministic order matching the source page. Optional: if empty, the
	// map's natural iteration order is used.
	CaracteristicasOrder []string `yaml:"-"`
}

// Cabecera is the heading information shown on page 1 of the PDF.
//
// Etiqueta (Sprint C, 24-05-2026): user-editable label for the small-caps
// top slot of the cover page. Typically the property type + operation, e.g.
// "Piso en alquiler" or "Ático en venta". Empty → top slot stays blank.
// The PDF renders this in uppercase, so any case in the YAML works.
type Cabecera struct {
	Etiqueta  string `yaml:"etiqueta,omitempty"`
	Titulo    string `yaml:"titulo"`
	Precio    string `yaml:"precio"`
	Resumen   string `yaml:"resumen"`
	Direccion string `yaml:"direccion"`
	Barrio    string `yaml:"barrio,omitempty"`
	Ciudad    string `yaml:"ciudad"`
}

// Read loads a PropertyData from the given .yaml file path.
func Read(path string) (*PropertyData, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	var p PropertyData
	if err := yamlv3.Unmarshal(b, &p); err != nil {
		return nil, fmt.Errorf("parse yaml: %w", err)
	}
	return &p, nil
}

// Write serialises the given PropertyData to the given path. The output uses
// 2-space indentation and forces the multiline string fields (`descripcion`,
// `notas_finales`) into the "|" literal block style.
func Write(path string, p *PropertyData) error {
	if p == nil {
		return errors.New("nil PropertyData")
	}

	node, err := buildNode(p)
	if err != nil {
		return err
	}

	var buf bytes.Buffer
	enc := yamlv3.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(node); err != nil {
		return fmt.Errorf("encode yaml: %w", err)
	}
	if err := enc.Close(); err != nil {
		return fmt.Errorf("close encoder: %w", err)
	}

	return os.WriteFile(path, buf.Bytes(), 0o644)
}

// buildNode constructs a yaml.v3 mapping node so we can:
//  1. Force literal block style on multi-line strings.
//  2. Preserve insertion order for `caracteristicas`.
func buildNode(p *PropertyData) (*yamlv3.Node, error) {
	root := &yamlv3.Node{Kind: yamlv3.MappingNode, Tag: "!!map"}

	addScalar := func(key, value string, multiline bool) {
		root.Content = append(root.Content,
			&yamlv3.Node{Kind: yamlv3.ScalarNode, Value: key},
			scalarValue(value, multiline),
		)
	}

	// Top-level metadata.
	addScalar("ref", p.Ref, false)
	addScalar("url", p.URL, false)
	addScalar("fecha_descarga", p.FechaDescarga, false)

	// cabecera (mapping).
	cab := &yamlv3.Node{Kind: yamlv3.MappingNode, Tag: "!!map"}
	cabKV := func(k, v string) {
		if v == "" {
			return
		}
		cab.Content = append(cab.Content,
			&yamlv3.Node{Kind: yamlv3.ScalarNode, Value: k},
			scalarValue(v, false),
		)
	}
	// cabAlways: writes the field even when empty, so the user always sees
	// the key and can fill it in with an editor before generating the PDF.
	// Owner spec (24-05-2026): etiqueta must always be present.
	cabAlways := func(k, v string) {
		cab.Content = append(cab.Content,
			&yamlv3.Node{Kind: yamlv3.ScalarNode, Value: k},
			scalarValue(v, false),
		)
	}
	cabAlways("etiqueta", p.Cabecera.Etiqueta)
	cabKV("titulo", p.Cabecera.Titulo)
	cabKV("precio", p.Cabecera.Precio)
	cabKV("resumen", p.Cabecera.Resumen)
	cabKV("direccion", p.Cabecera.Direccion)
	cabKV("barrio", p.Cabecera.Barrio)
	cabKV("ciudad", p.Cabecera.Ciudad)
	root.Content = append(root.Content,
		&yamlv3.Node{Kind: yamlv3.ScalarNode, Value: "cabecera"},
		cab,
	)

	// caracteristicas (mapping with deterministic order if provided).
	if len(p.Caracteristicas) > 0 {
		ch := &yamlv3.Node{Kind: yamlv3.MappingNode, Tag: "!!map"}
		keys := p.CaracteristicasOrder
		if len(keys) == 0 {
			for k := range p.Caracteristicas {
				keys = append(keys, k)
			}
		}
		seen := make(map[string]bool, len(keys))
		for _, k := range keys {
			if seen[k] {
				continue
			}
			seen[k] = true
			v, ok := p.Caracteristicas[k]
			if !ok || v == "" {
				continue
			}
			ch.Content = append(ch.Content,
				&yamlv3.Node{Kind: yamlv3.ScalarNode, Value: k},
				scalarValue(v, false),
			)
		}
		// Append any keys present in the map but missing from the order list.
		for k, v := range p.Caracteristicas {
			if seen[k] || v == "" {
				continue
			}
			ch.Content = append(ch.Content,
				&yamlv3.Node{Kind: yamlv3.ScalarNode, Value: k},
				scalarValue(v, false),
			)
		}
		if len(ch.Content) > 0 {
			root.Content = append(root.Content,
				&yamlv3.Node{Kind: yamlv3.ScalarNode, Value: "caracteristicas"},
				ch,
			)
		}
	}

	if p.TituloDescripcion != "" {
		addScalar("titulo_descripcion", p.TituloDescripcion, false)
	}
	if p.Descripcion != "" {
		addScalar("descripcion", p.Descripcion, true)
	}
	if p.TituloGaleria != "" {
		addScalar("titulo_galeria", p.TituloGaleria, false)
	}
	// Owner spec (24-05-2026): titulo_notas y notas_finales se escriben
	// siempre — vacíos por defecto — para que el usuario los vea y los
	// rellene si quiere añadir una sección de notas al PDF. Si los deja
	// vacíos, el generador no añade la página de notas.
	addScalar("titulo_notas", p.TituloNotas, false)
	addScalar("notas_finales", p.NotasFinales, true)

	return root, nil
}

// scalarValue returns a yaml ScalarNode. If multiline=true (or the value
// contains a newline), forces the literal block "|" style.
func scalarValue(v string, multiline bool) *yamlv3.Node {
	style := yamlv3.Style(0)
	if multiline || containsNewline(v) {
		style = yamlv3.LiteralStyle
	}
	return &yamlv3.Node{
		Kind:  yamlv3.ScalarNode,
		Value: v,
		Style: style,
	}
}

func containsNewline(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] == '\n' {
			return true
		}
	}
	return false
}
