// Package buildinfo хранит версию сборки.
// Значения подставляются при сборке через -ldflags:
//
//	-X github.com/slchumak75-coder/sayt-vigruzka/internal/buildinfo.Version=v1.0.0
//	-X github.com/slchumak75-coder/sayt-vigruzka/internal/buildinfo.Commit=abcdef1
package buildinfo

// Version — версия (тег git или "dev").
var Version = "dev"

// Commit — короткий хэш коммита (может быть пустым).
var Commit = ""
