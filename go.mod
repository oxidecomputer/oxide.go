module github.com/oxidecomputer/oxide.go

go 1.27.5

require github.com/BurntSushi/toml v1.6.0

retract (
	[v0.0.7-rc.1, v0.0.7-rc.6]
	v0.0.7-rc.1
	[v0.0.1, v0.0.23]
	v0.0.1
)
