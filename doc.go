// Package img is the root of a library of fast image encoders and decoders in
// pure Go. It has no code of its own: each format is a package below it.
//
// All of them have the functions Decode, DecodeBytes, DecodeConfig and Encode,
// and register with the standard library's package image. Package rgb converts
// decoded photos to RGB with smooth color.
//
// Build with GOEXPERIMENT=simd for full speed on amd64.
package img
