package core

// Msg is a sentence the web app shows to the owner, as data. Key names the sentence and
// Params fill it. The web app renders it in the language of the owner. The English text
// stored beside it stays the fallback for rows without a key and for keys the web app does
// not know.
//
// A parameter is a string, a number, a Msg, or a list of those. The web app renders a Msg
// parameter the same way, so one sentence can hold another.
type Msg struct {
	Key    string         `json:"key"`
	Params map[string]any `json:"params,omitempty"`
}

// NewMsg returns a message. kv are pairs of a parameter name and its value.
// A trailing name without a value is dropped.
func NewMsg(key string, kv ...any) Msg {
	m := Msg{Key: key}
	for i := 0; i+1 < len(kv); i += 2 {
		name, ok := kv[i].(string)
		if !ok {
			continue
		}
		if m.Params == nil {
			m.Params = map[string]any{}
		}
		m.Params[name] = kv[i+1]
	}
	return m
}

// IsZero reports whether the message has no key.
func (m Msg) IsZero() bool { return m.Key == "" }
