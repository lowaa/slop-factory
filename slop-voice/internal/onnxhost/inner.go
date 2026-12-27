package onnxhost

import "google.golang.org/protobuf/encoding/protowire"

// The fields of onnx.proto that name an output, and the type float32.
const (
	modelGraph    = 7
	graphOutput   = 12
	valueName     = 1
	valueType     = 2
	typeTensor    = 1
	tensorElement = 1
	float32s      = 1
)

// Revealing is what to put after a model's file for it to hand out inner too: a
// message that is there twice is read as one, with the lists of both.
func Revealing(inner []string) []byte {
	element := protowire.AppendVarint(protowire.AppendTag(nil, tensorElement, protowire.VarintType), float32s)
	var graph []byte
	for _, name := range inner {
		value := field(nil, valueName, []byte(name))
		value = field(value, valueType, field(nil, typeTensor, element))
		graph = field(graph, graphOutput, value)
	}
	return field(nil, modelGraph, graph)
}

func field(to []byte, n protowire.Number, of []byte) []byte {
	return protowire.AppendBytes(protowire.AppendTag(to, n, protowire.BytesType), of)
}
