package panel

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
	"git.h0stb3rry.org/cblstk/cblstk/internal/properties"
)

// ErrInvalidProperties means values server.properties can't take.
var ErrInvalidProperties = errors.New("invalid properties")

// PropertyKind is how a property is filled in.
type PropertyKind int

// The kinds of property.
const (
	PropertyText PropertyKind = iota + 1
	PropertyNumber
	PropertyChoice
)

// maxPropertyText is the most characters a text property may have.
const maxPropertyText = 1024

// Property is one setting in server.properties.
type Property struct {
	Key, Label string
	Kind       PropertyKind
	Min, Max   int      // of a number
	Choices    []string // of a choice
	Value      string

	starter string // its value in the form for a new file; see textStarters
}

// Properties are the settings of a server that a form can show.
type Properties struct {
	Fields []Property
	Sum    string // the file's SHA-256, "" for a new one
	New    bool   // the server has not written its file yet
}

func onOff(key, label, starter string) Property {
	return Property{Key: key, Label: label, Kind: PropertyChoice, Choices: []string{"true", "false"}, starter: starter}
}

func choice(key, label, starter string, choices ...string) Property {
	return Property{Key: key, Label: label, Kind: PropertyChoice, Choices: choices, starter: starter}
}

func number(key, label, starter string, min, max int) Property {
	return Property{Key: key, Label: label, Kind: PropertyNumber, Min: min, Max: max, starter: starter}
}

func text(key, label string) Property {
	return Property{Key: key, Label: label, Kind: PropertyText}
}

// knownProperties are the settings the form has a field for, in its order.
// The port is not one: cblstk passes it to the server itself.
var knownProperties = []Property{
	text("motd", "Message in the server list"),
	number("max-players", "Player limit", "20", 0, 100000),
	choice("gamemode", "Game mode", "survival", "survival", "creative", "adventure", "spectator"),
	onOff("force-gamemode", "Reset the game mode when a player joins", ""),
	choice("difficulty", "Difficulty", "easy", "peaceful", "easy", "normal", "hard"),
	onOff("hardcore", "Hardcore", "false"),
	text("level-seed", "World seed"),
	text("level-name", "World folder"),
	choice("level-type", "World type", "", "minecraft:normal", "minecraft:flat", "minecraft:large_biomes", "minecraft:amplified"),
	onOff("online-mode", "Check players' accounts with Mojang", "true"),
	onOff("white-list", "Whitelist", "false"),
	onOff("enforce-whitelist", "Kick players taken off the whitelist", ""),
	onOff("pvp", "Players can hurt each other", ""),
	onOff("allow-flight", "Allow flight", ""),
	onOff("allow-nether", "The Nether", ""),
	onOff("spawn-monsters", "Monsters", ""),
	onOff("enable-command-block", "Command blocks", ""),
	number("spawn-protection", "Blocks protected around the spawn", "", 0, 100000),
	number("view-distance", "View distance, in chunks", "", 2, 32),
	number("simulation-distance", "Simulation distance, in chunks", "", 2, 32),
	number("player-idle-timeout", "Minutes before an idle player is kicked, 0 for never", "", 0, 100000),
	number("op-permission-level", "What operators may do, from 1 to 4", "", 0, 4),
}

// textStarters are the text properties of a new file's form, which start
// empty.
var textStarters = []string{"motd", "level-seed"}

// inRange reports whether value is a number p can have.
func (p Property) inRange(value string) bool {
	n, err := strconv.Atoi(value)
	return err == nil && n >= p.Min && n <= p.Max
}

// problem says what is wrong with value for p, or "".
func (p Property) problem(value string) string {
	switch p.Kind {
	case PropertyNumber:
		if !p.inRange(value) {
			return fmt.Sprintf("%s: a whole number from %d to %d.", p.Label, p.Min, p.Max)
		}
	case PropertyChoice:
		if !slices.Contains(p.Choices, value) {
			return fmt.Sprintf("%s: one of %s.", p.Label, strings.Join(p.Choices, ", "))
		}
	case PropertyText:
		if len([]rune(value)) > maxPropertyText || strings.ContainsFunc(value, unicode.IsControl) {
			return fmt.Sprintf("%s: one line of at most %d characters.", p.Label, maxPropertyText)
		}
	}
	return ""
}

// propertiesFile is where a server keeps its properties.
const propertiesFile = "server.properties"

func propertiesPath() (nodeapi.FilePath, error) { return nodeapi.ParseFilePath(propertiesFile) }

// readProperties reads srv's server.properties, and its SHA-256: none for a
// server without one.
func (s *Service) readProperties(ctx context.Context, srv Server) (f properties.File, sum string, err error) {
	p, err := propertiesPath()
	if err != nil {
		return f, "", err
	}
	data, err := s.readSmall(ctx, srv, p)
	if errors.Is(err, nodeapi.ErrNoFile) {
		return f, "", nil
	}
	if err != nil {
		return f, "", err
	}
	hash := sha256.Sum256(data)
	return properties.Parse(string(data)), hex.EncodeToString(hash[:]), nil
}

// Properties returns the settings in server id's server.properties that
// cblstk knows. A server that never started has no file: it gets a few to
// begin with, and writes the rest itself. by needs owner or better.
func (s *Service) Properties(ctx context.Context, by Actor, id int64) (Properties, error) {
	srv, err := s.allowed(ctx, by, id, RoleOwner)
	if err != nil {
		return Properties{}, err
	}
	f, sum, err := s.readProperties(ctx, srv)
	if err != nil {
		return Properties{}, err
	}
	ps := Properties{Sum: sum, New: sum == ""}
	for _, p := range knownProperties {
		value, ok := f.Get(p.Key)
		if ps.New {
			value, ok = p.starter, p.starter != "" || slices.Contains(textStarters, p.Key)
		}
		if !ok {
			continue
		}
		p.Value = value
		if p.Kind == PropertyChoice && !slices.Contains(p.Choices, value) {
			p.Choices = append([]string{value}, p.Choices...) // an older Minecraft's
		}
		ps.Fields = append(ps.Fields, p)
	}
	return ps, nil
}

// SetProperties gives settings in server id's server.properties their
// values. sum is the SHA-256 of the file they were chosen on, "" for none:
// with another file there by now, nothing is changed. A value that is what
// it was is always fine. What is wrong comes back as a ProblemsError. by
// needs owner or better.
func (s *Service) SetProperties(ctx context.Context, by Actor, id int64, sum string, values map[string]string) error {
	srv, err := s.allowed(ctx, by, id, RoleOwner)
	if err != nil {
		return err
	}
	f, now, err := s.readProperties(ctx, srv)
	if err != nil {
		return err
	}
	if now != sum {
		return fmt.Errorf("%w: server.properties", nodeapi.ErrFileChanged)
	}
	before := f.String()
	if err := setAll(&f, values); err != nil {
		return err
	}
	if f.String() == before {
		return nil
	}
	if err := s.storeProperties(ctx, srv, f, sum); err != nil {
		return err
	}
	s.audit(ctx, by, srv.ID, "file_write", propertiesFile)
	return nil
}

// storeProperties writes f as srv's server.properties, over the file with
// the SHA-256 sum, or as a new one if that is "".
func (s *Service) storeProperties(ctx context.Context, srv Server, f properties.File, sum string) error {
	p, err := propertiesPath()
	if err != nil {
		return err
	}
	return s.node.WriteFile(ctx, srv.spec(), p, nodeapi.WriteRule{Sum: sum}, strings.NewReader(f.String()))
}

// setAll sets values in f, or returns everything wrong with them.
func setAll(f *properties.File, values map[string]string) error {
	var problems []string
	known := 0
	for _, p := range knownProperties {
		value, ok := values[p.Key]
		if !ok {
			continue
		}
		known++
		if have, ok := f.Get(p.Key); ok && have == value {
			continue
		}
		if problem := p.problem(value); problem != "" {
			problems = append(problems, problem)
			continue
		}
		f.Set(p.Key, value)
	}
	if known < len(values) {
		problems = append(problems, "Some of these are not settings cblstk changes here, such as server-port.")
	}
	if len(problems) > 0 {
		return &ProblemsError{What: ErrInvalidProperties, Problems: problems}
	}
	return nil
}
