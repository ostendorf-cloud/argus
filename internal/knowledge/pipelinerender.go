package knowledge

import (
	"fmt"
	"strings"

	"github.com/ostendorf-cloud/argus/internal/frontmatter"
)

// PipelineFile is the path of the file of a pipeline in the configuration repository.
func PipelineFile(name string) string { return PipelineDir + "/" + name + ".yaml" }

// PipelineProblem is a problem of a pipeline definition with the field it belongs to. Field
// is a path such as "description" or "steps[1].model", or empty for a problem of the whole
// definition.
type PipelineProblem struct {
	Field   string
	Message string
}

// RenderPipeline writes a pipeline in its canonical form: the keys in a fixed order, a plain
// scalar where one reads back unchanged and a double-quoted one otherwise, and a block scalar
// for a text with several lines. It returns the text and, for every line of it, the field the
// line belongs to. The renderer writes the required keys of a step also when they are empty,
// so that the parser reports them at their line. Provider is left out when it is the only
// provider, because the parser fills it in.
func RenderPipeline(p Pipeline) (string, []string) {
	var b strings.Builder
	var fields []string
	line := func(field, text string) {
		b.WriteString(text)
		b.WriteByte('\n')
		fields = append(fields, field)
	}
	line("version", "version: "+PipelineVersion)
	line("name", "name: "+yamlScalar(p.Name))
	line("description", "description: "+yamlScalar(p.Description))
	line("kind", "kind: "+yamlScalar(p.Kind))
	line("steps", "steps:")
	for i, st := range p.Steps {
		prefix := fmt.Sprintf("steps[%d]", i)
		lead := "  - "
		key := func() string {
			s := lead
			lead = "    "
			return s
		}
		one := func(name, value string) {
			line(prefix+"."+name, key()+name+": "+yamlScalar(value))
		}
		text := func(name, value string) {
			field := prefix + "." + name
			if !strings.Contains(value, "\n") {
				line(field, key()+name+": "+yamlScalar(value))
				return
			}
			if !blockOK(value) {
				line(field, key()+name+": "+frontmatter.Quote(value))
				return
			}
			body := strings.TrimRight(value, "\n")
			header := "|-"
			if len(value) > len(body) {
				header = "|"
			}
			line(field, key()+name+": "+header)
			for _, l := range strings.Split(body, "\n") {
				if l == "" {
					line(field, "")
					continue
				}
				line(field, "      "+l)
			}
		}
		one("id", st.ID)
		one("kind", st.Kind)
		if st.Provider != "" && st.Provider != ProviderClaude {
			one("provider", st.Provider)
		}
		for _, f := range []struct{ name, value string }{{"model", st.Model}, {"effort", st.Effort}} {
			if f.value != "" {
				one(f.name, f.value)
			}
		}
		if st.Instructions != "" {
			text("instructions", st.Instructions)
		}
		own := st.Kind == KindSession
		if st.Brief != "" || own {
			text("brief", st.Brief)
		}
		if st.Access != "" || own {
			one("access", st.Access)
		}
		if st.Result != "" || own {
			one("result", st.Result)
		}
	}
	return b.String(), fields
}

// yamlScalar writes a one line value. A plain scalar is used when the parser reads it back
// unchanged, otherwise the value is double-quoted.
func yamlScalar(s string) string {
	if plainOK(s) {
		return s
	}
	return frontmatter.Quote(s)
}

func plainOK(s string) bool {
	if s == "" || s != strings.TrimSpace(s) || strings.ContainsAny(s, "\n\r") {
		return false
	}
	c := s[0]
	if (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') && (c < '0' || c > '9') {
		return false
	}
	return !strings.Contains(s, " #") && !strings.Contains(s, ": ") && !strings.HasSuffix(s, ":")
}

// blockOK reports whether a text with several lines survives as a block scalar. The parser
// takes the indentation from the first line that is not blank, and it reads a line of spaces
// as an empty line. The list reader also drops one empty line at the end of an entry, so a text
// with more than one final line feed cannot be a block. A text that breaks one of these rules is
// written double-quoted.
func blockOK(s string) bool {
	if strings.TrimSpace(s) == "" || strings.Contains(s, "\r") || strings.HasSuffix(s, "\n\n") {
		return false
	}
	first := true
	for _, l := range strings.Split(s, "\n") {
		if l == "" {
			continue
		}
		if strings.TrimLeft(l, " ") == "" {
			return false
		}
		if first && l[0] == ' ' {
			return false
		}
		first = false
	}
	return true
}

// CheckPipelineDefinition renders a pipeline definition from the app and checks it with the
// rules that apply to a file of the repository: the text is parsed as the file
// pipeline/<name>.yaml. It returns the text, the pipeline as the parser read it and the
// problems with their fields. The text is complete only when there is no problem. A definition
// that the parser reads differently from what was sent is a problem of its own, so what the
// owner saw is what the file holds.
func CheckPipelineDefinition(p Pipeline) (string, Pipeline, []PipelineProblem) {
	p = trimPipeline(p)
	if !pipelineNameRE.MatchString(p.Name) {
		return "", Pipeline{}, []PipelineProblem{{Field: "name",
			Message: "name must be 1 to 40 characters of a-z, 0-9 and -, start with a letter and end with a letter or digit"}}
	}
	if len(p.Steps) > MaxPipelineSteps {
		return "", Pipeline{}, []PipelineProblem{{Field: "steps", Message: fmt.Sprintf("a pipeline has at most %d steps", MaxPipelineSteps)}}
	}
	text, fields := RenderPipeline(p)
	file := PipelineFile(p.Name)
	parsed, ps := ParsePipeline(file, []byte(text))
	var out []PipelineProblem
	for _, pr := range ps {
		if pr.Warning {
			continue
		}
		field := pr.Field
		if field == "" && pr.Line > 0 && pr.Line <= len(fields) {
			field = fields[pr.Line-1]
		}
		out = append(out, PipelineProblem{Field: field, Message: pr.Message})
	}
	if len(out) > 0 {
		return text, Pipeline{}, out
	}
	if again, _ := RenderPipeline(parsed); again != text {
		return text, Pipeline{}, []PipelineProblem{{Message: "the definition cannot be written as a file that reads back the same"}}
	}
	return text, parsed, nil
}

// trimPipeline removes the space around the values of one line, as the parser does. The
// copy shares nothing with the argument.
func trimPipeline(p Pipeline) Pipeline {
	p.Name, p.Kind, p.Description = strings.TrimSpace(p.Name), strings.TrimSpace(p.Kind), strings.TrimSpace(p.Description)
	steps := make([]PipelineStep, len(p.Steps))
	for i, st := range p.Steps {
		st.ID, st.Kind, st.Provider = strings.TrimSpace(st.ID), strings.TrimSpace(st.Kind), strings.TrimSpace(st.Provider)
		st.Model, st.Effort = strings.TrimSpace(st.Model), strings.TrimSpace(st.Effort)
		st.Access, st.Result = strings.TrimSpace(st.Access), strings.TrimSpace(st.Result)
		steps[i] = st
	}
	p.Steps = steps
	return p
}
