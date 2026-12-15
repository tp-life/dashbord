package notes

import (
	"encoding/json"
	"errors"

	"dashbord/internal/store"
)

const excalidrawExt = ".excalidraw"

// diagramFileMeta is what a note archive stores about a diagram besides its SVG preview.
type diagramFileMeta struct {
	Title  string `json:"title"`
	Kind   string `json:"kind"`
	Scene  string `json:"scene,omitempty"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
}

// excalidrawFileKey holds the title and size inside an exported .excalidraw file; Excalidraw
// ignores keys it does not know.
const excalidrawFileKey = "dashbord"

// excalidrawFile renders an Excalidraw diagram as a standalone .excalidraw file.
func excalidrawFile(d store.NoteDiagram) ([]byte, error) {
	doc := map[string]json.RawMessage{}
	if err := json.Unmarshal([]byte(d.SceneJSON), &doc); err != nil {
		return nil, err
	}
	meta, err := json.Marshal(diagramFileMeta{Title: d.Title, Kind: d.Kind, Width: d.Width, Height: d.Height})
	if err != nil {
		return nil, err
	}
	doc[excalidrawFileKey] = meta
	return json.Marshal(doc)
}

// parseExcalidrawFile reads a .excalidraw file back into a diagram scene.
func parseExcalidrawFile(raw []byte) (diagramFileMeta, error) {
	var out diagramFileMeta
	doc := map[string]json.RawMessage{}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return out, err
	}
	if _, ok := doc["elements"]; !ok {
		return out, errors.New("不是 Excalidraw 文件")
	}
	if meta, ok := doc[excalidrawFileKey]; ok {
		_ = json.Unmarshal(meta, &out)
		delete(doc, excalidrawFileKey)
	}
	scene, err := json.Marshal(doc)
	if err != nil {
		return out, err
	}
	out.Kind, out.Scene = store.DiagramKindExcalidraw, string(scene)
	return out, nil
}
