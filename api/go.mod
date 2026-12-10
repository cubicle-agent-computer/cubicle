module github.com/cubicle-agent-computer/cubicle/api

go 1.26.2

require github.com/cloudflare/circl v1.6.5

require (
	github.com/cubicle-agent-computer/cubicle/aws v0.0.0
	golang.org/x/crypto v0.54.0 // indirect
	golang.org/x/sys v0.47.0 // indirect
)

replace github.com/cubicle-agent-computer/cubicle/aws => ../aws
