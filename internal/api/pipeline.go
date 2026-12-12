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

// PipelineSource is the answer of GET /api/v1/pipelines/{name}/source: what the editor
// starts from.
type PipelineSource struct {
	Pipeline Pipeline `json:"pipeline"`
	// Text is the file of the active state, or the file at the head of the default branch of
	// the configuration repository when that differs, see NewerThanActive. It is empty for a
	// built-in pipeline or a name without a file.
	Text string `json:"text"`
	// Base names the version of the file the editor started from: the SHA-256 of the file in
	// Text, empty when there is no such file. A save sends it back.
	Base string `json:"base"`
	// NewerThanActive is true when the head of the default branch holds another version of the
	// file than the active state. Text, Base and Pipeline are then the version of the branch.
	NewerThanActive bool `json:"newer_than_active"`
	// Commit is the commit of the active state, empty when none is active.
	Commit string `json:"commit"`
	// ConfigRepository is the owner/name of the configuration repository, empty when none is set.
	ConfigRepository string `json:"config_repository"`
	// OpenWorkItemID is the open work item that changes this file, empty when there is none.
	OpenWorkItemID string `json:"open_work_item_id"`
}

// PipelineEdit is the structured definition of a pipeline from the editor. Base is the Base of
// the PipelineSource the editor started from.
type PipelineEdit struct {
	Name        string         `json:"name"`
	Kind        string         `json:"kind"`
	Description string         `json:"description"`
	Steps       []PipelineStep `json:"steps"`
	Base        string         `json:"base"`
}

// PipelineProblem is a problem of a definition. Field is a path such as "description" or
// "steps[1].model" and empty for a problem of the whole definition.
type PipelineProblem struct {
	Field   string `json:"field"`
	Message string `json:"message"`
}

// PipelinePreview is the answer of POST /api/v1/pipelines/preview: the file that the
// definition produces, and the problems the validation found. Text is empty when there are
// problems that stop the rendering.
type PipelinePreview struct {
	Text     string            `json:"text"`
	Problems []PipelineProblem `json:"problems"`
}

// PipelineRemove is the request to delete the file of a pipeline. Base is the Base of the
// PipelineSource of that pipeline.
type PipelineRemove struct {
	Base string `json:"base"`
}
