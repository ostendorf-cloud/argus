package api

// MaxPipelineInstruction is the longest instruction to change the pipelines, in characters.
const MaxPipelineInstruction = 4000

// PipelineStep is one step of a pipeline. Model and Effort are the values that apply.
type PipelineStep struct {
	ID           string `json:"id"`
	Kind         string `json:"kind"`
	Provider     string `json:"provider,omitempty"`
	Model        string `json:"model,omitempty"`
	Effort       string `json:"effort,omitempty"`
	Instructions string `json:"instructions,omitempty"`
	Brief        string `json:"brief,omitempty"`
	Access       string `json:"access,omitempty"`
	Result       string `json:"result,omitempty"`
}

// Pipeline is one pipeline of the active state of the configuration repository, or a
// built-in one that describes what Argus runs when the repository defines none. All text
// of a pipeline is plain text.
type Pipeline struct {
	Name        string         `json:"name"`
	Kind        string         `json:"kind"`
	Description string         `json:"description"`
	BuiltIn     bool           `json:"built_in"`
	Path        string         `json:"path,omitempty"`
	Steps       []PipelineStep `json:"steps"`
}

// PipelineList is the answer of GET /api/v1/pipelines.
type PipelineList struct {
	Pipelines []Pipeline `json:"pipelines"`
	// BuiltIn is true when the list shows the built-in pipelines because the active state
	// defines none, or because no state is active.
	BuiltIn bool `json:"built_in"`
	// ConfigRepository is the owner/name of the configuration repository, empty when none is set.
	ConfigRepository string `json:"config_repository"`
	// Commit is the commit of the active state, empty when none is active.
	Commit string `json:"commit"`
}

// PipelineChoice is a development pipeline a plan may choose for a slice.
type PipelineChoice struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	// Default is true for the pipeline a slice without a choice runs by.
	Default bool `json:"default"`
}

// PipelineChange is the instruction to change the pipelines, in words.
type PipelineChange struct {
	Instruction string `json:"instruction"`
}

// PipelineChangeCreated names the work item that carries out the change.
type PipelineChangeCreated struct {
	WorkItemID string `json:"work_item_id"`
}
