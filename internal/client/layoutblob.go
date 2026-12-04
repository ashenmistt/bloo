package client

import (
	"glide-go/internal/layout"
	"glide-go/internal/proto"
)

// serializedNode mirrors layout.Node for the opaque blob the server
// stores and hands back on attach. The server never interprets this —
// it's pure client state — so any encoding works; msgpack is reused
// here since it's already a dependency via internal/proto.
type serializedNode struct {
	Leaf        bool            `msgpack:"leaf"`
	PaneID      uint32          `msgpack:"pane_id"`
	Orientation int             `msgpack:"orientation"`
	Ratio       float64         `msgpack:"ratio"`
	First       *serializedNode `msgpack:"first"`
	Second      *serializedNode `msgpack:"second"`
}

type layoutBlob struct {
	Workspaces map[int]*serializedNode `msgpack:"workspaces"`
	Zoomed     map[int]uint32          `msgpack:"zoomed"`
}

func toSerialized(n *layout.Node) *serializedNode {
	if n == nil {
		return nil
	}
	return &serializedNode{
		Leaf: n.Leaf, PaneID: n.PaneID,
		Orientation: int(n.Orientation), Ratio: n.Ratio,
		First: toSerialized(n.First), Second: toSerialized(n.Second),
	}
}

func fromSerialized(n *serializedNode) *layout.Node {
	if n == nil {
		return nil
	}
	return &layout.Node{
		Leaf: n.Leaf, PaneID: n.PaneID,
		Orientation: layout.Orientation(n.Orientation), Ratio: n.Ratio,
		First: fromSerialized(n.First), Second: fromSerialized(n.Second),
	}
}

func encodeLayoutBlob(workspaces map[int]*layout.Node, zoomed map[int]uint32) []byte {
	blob := layoutBlob{Workspaces: make(map[int]*serializedNode), Zoomed: zoomed}
	for ws, tree := range workspaces {
		blob.Workspaces[ws] = toSerialized(tree)
	}
	data, err := proto.Marshal(blob)
	if err != nil {
		return nil
	}
	return data
}

func decodeLayoutBlob(data []byte) (map[int]*layout.Node, map[int]uint32) {
	if len(data) == 0 {
		return nil, nil
	}
	var blob layoutBlob
	if err := proto.DecodeControl(data, &blob); err != nil {
		return nil, nil
	}
	out := make(map[int]*layout.Node, len(blob.Workspaces))
	for ws, sn := range blob.Workspaces {
		out[ws] = fromSerialized(sn)
	}
	return out, blob.Zoomed
}
