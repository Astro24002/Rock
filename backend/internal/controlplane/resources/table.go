package resources

import (
	"strconv"
	"strings"
)

// Request the API server's printer columns (including priority > 0, as in -o wide).
const tableAccept = "application/json;as=Table;g=meta.k8s.io;v=v1"

type WideCell struct {
	Column string `json:"column"`
	Value  string `json:"value"`
}

type collectionPage[T any] struct {
	Kind, APIVersion  string
	Metadata          struct{ Continue string }
	Items             []T
	ColumnDefinitions []struct{ Name string }
	Rows              []struct {
		Cells  []any
		Object T
	}
}

// Keep the structured object for identity, filtering and detail views. Only
// scalar table cells cross the API boundary, never the embedded object.
func (p *collectionPage[T]) unpack(kind string, table, metadataOnly bool) ([][]WideCell, error) {
	if p.Kind != "Table" {
		if p.Items == nil || (metadataOnly && (p.Kind != "PartialObjectMetadataList" || p.APIVersion != "meta.k8s.io/v1")) {
			return nil, ErrUnavailable
		}
		return nil, nil
	}
	if !table || p.APIVersion != "meta.k8s.io/v1" || p.Items != nil || len(p.ColumnDefinitions) == 0 || len(p.Rows) > 100 {
		return nil, ErrUnavailable
	}
	var fields []string
	for _, col := range p.ColumnDefinitions {
		field := strings.ToUpper(col.Name)
		if metadataOnly && field != "NAME" && field != "AGE" && field != "DATA" && !(field == "TYPE" && kind == "secrets") {
			return nil, ErrUnavailable
		}
		fields = append(fields, field)
	}
	rows := make([][]WideCell, len(p.Rows))
	for i, row := range p.Rows {
		if len(row.Cells) != len(fields) {
			return nil, ErrUnavailable
		}
		for j, cell := range row.Cells {
			var text string
			switch v := cell.(type) {
			case string:
				text = v
			case bool:
				text = strconv.FormatBool(v)
			case float64:
				text = strconv.FormatFloat(v, 'f', -1, 64)
			case nil:
				text = "<none>"
			default:
				return nil, ErrUnavailable
			}
			if metadataOnly && fields[j] == "DATA" {
				if _, err := strconv.ParseUint(text, 10, 32); err != nil {
					return nil, ErrUnavailable
				}
			}
			rows[i] = append(rows[i], WideCell{Column: fields[j], Value: text})
		}
		p.Items = append(p.Items, row.Object)
	}
	return rows, nil
}
