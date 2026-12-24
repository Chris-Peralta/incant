module github.com/Chris-Peralta/incant

go 1.27

require (
	github.com/gen2brain/malgo v0.11.27
	github.com/k2-fsa/sherpa-onnx-go/v2 v2.0.4
	golang.org/x/sys v0.51.0
)

require (
	github.com/k2-fsa/sherpa-onnx-go-linux/v2 v2.0.4 // indirect
	github.com/k2-fsa/sherpa-onnx-go-macos/v2 v2.0.4 // indirect
	github.com/k2-fsa/sherpa-onnx-go-windows/v2 v2.0.4 // indirect
)

replace github.com/k2-fsa/sherpa-onnx-go-linux/v2 => ../sherpa-onnx-go-linux
