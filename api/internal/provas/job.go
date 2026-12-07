package provas

// TipoJobDraftExam is the job type the worker consumes to draft an exam
// (docs/spec/jobs.md).
const TipoJobDraftExam = "draft_exam"

// PayloadDraftExam is the input of the draft_exam job. The queue carries only
// references: object keys, never files, and nothing about the class, the
// professor or students.
type PayloadDraftExam struct {
	Tipo       Tipo          `json:"tipo"`
	Materiais  []MaterialJob `json:"materiais"`
	Parametros Parametros    `json:"parametros"`
}

// MaterialJob is one class material the worker reads from the object storage.
type MaterialJob struct {
	ID    int64  `json:"id"`
	Chave string `json:"chave"`
	Tipo  string `json:"tipo"`
}

// ResultadoDraftExam is what the worker writes to jobs.result. The API checks it
// strictly before any of it becomes a question.
type ResultadoDraftExam struct {
	Modelo       string       `json:"modelo"`
	VersaoPrompt string       `json:"versao_prompt"`
	Questoes     []QuestaoJob `json:"questoes"`
}

// QuestaoJob is one suggested question. Gabarito is the 0-based index of the
// right alternative (objetiva); Criterio is the grading criterion (discursiva).
type QuestaoJob struct {
	Tipo         TipoQuestao `json:"tipo"`
	Enunciado    string      `json:"enunciado"`
	Alternativas []string    `json:"alternativas,omitempty"`
	Gabarito     *int        `json:"gabarito,omitempty"`
	Criterio     string      `json:"criterio,omitempty"`
	Pontos       float64     `json:"pontos"`
}
