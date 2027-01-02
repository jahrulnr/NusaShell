package appdocker

// Starter is a template to begin from, for an owner who never wrote a
// Dockerfile. All of them run as root, so a package manager works.
type Starter struct {
	ID          string        `json:"id"`
	Name        string        `json:"name"`
	Description string        `json:"description"`
	Template    TemplateInput `json:"template"`
}

// Starters lists them. The official language images bring Git, curl, and a
// compiler along.
func Starters() []Starter {
	make := func(id, name, description, dockerfile string) Starter {
		return Starter{ID: id, Name: name, Description: description,
			Template: TemplateInput{Name: name, Dockerfile: dockerfile, Settings: DefaultSettings()}}
	}
	return []Starter{
		make("general", "General", "Ubuntu with Git, Python, and common tools", `FROM ubuntu:26.04
RUN apt-get update \
 && apt-get install -y --no-install-recommends \
      build-essential ca-certificates curl git jq less \
      python3 python3-pip python3-venv ripgrep unzip
`),
		make("node", "Node.js", "The newest long-term release, with npm and Git", "FROM node:lts\n"),
		make("python", "Python", "The newest release, with pip and Git", "FROM python:3\n"),
		make("go", "Go", "The newest release, with Git", "FROM golang:1\n"),
		make("alpine", "Small", "Alpine with Git and a shell, for quick tests", "FROM alpine:3\nRUN apk add --no-cache bash curl git ripgrep\n"),
	}
}
