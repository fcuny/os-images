module fcuny.net/os-images

go 1.27.5

// To run them with `go tool`, such as `go tool image`.
tool (
	fcuny.net/os-images/cmd/gce
	fcuny.net/os-images/cmd/image
	fcuny.net/os-images/cmd/image-vuln
	fcuny.net/os-images/cmd/site-image
)
