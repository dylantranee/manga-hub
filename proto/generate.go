// Package proto holds the Protocol Buffer contracts. Regenerate stubs with:
//
//	go generate ./proto
package proto

//go:generate protoc --go_out=. --go_opt=paths=source_relative --go-grpc_out=. --go-grpc_opt=paths=source_relative catalog/v1/catalog.proto
