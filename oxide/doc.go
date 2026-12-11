// Package oxide provides an idiomatic Go client for the Oxide Region API.
//
// Create a client with NewClient and call operations through its nested service
// fields, such as client.Instances.List, client.Projects.Create, or
// client.System.Networking.BGPConfigList.
//
//go:generate go run ../cmd/oxidegen generate -config ../generator.toml
package oxide
