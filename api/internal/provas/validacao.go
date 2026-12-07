package provas

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Text limits, in characters.
const (
	maxTitulo       = 200
	maxEnunciado    = 5000
	maxAlternativa  = 1000
	maxCriterio     = 5000
	maxModelo       = 200
	maxVersaoPrompt = 100
	// maxGrupos bounds the groups of one request.
	maxGrupos = 10
	// maxMateriais bounds the materials of one draft request.
	maxMateriais = 10
	// maxResultado bounds the worker result read from jobs.result.
	maxResultado = 8 << 20
)

// texto trims s and checks it has 1..max characters of valid UTF-8, with no
// control characters other than line breaks and tabs when multilinha, and no
// format characters (bidi overrides, zero-width marks) that could make an
// alternative show up in a misleading order.
func texto(s string, maxLen int, multilinha bool) (string, bool) {
	s = strings.TrimSpace(s)
	if s == "" || !utf8.ValidString(s) || utf8.RuneCountInString(s) > maxLen {
		return "", false
	}
	for _, r := range s {
		if multilinha && (r == '\n' || r == '\r' || r == '\t') {
			continue
		}
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == '\u2028' || r == '\u2029' {
			return "", false
		}
	}
	return s, true
}

// pontosValidos accepts 0 < p <= maxPontos with at most two decimal places.
func pontosValidos(p, maxPontos float64) bool {
	if math.IsNaN(p) || math.IsInf(p, 0) || p <= 0 || p > maxPontos {
		return false
	}
	c := p * 100
	return math.Abs(c-math.Round(c)) < 1e-6
}

func validarTipo(t Tipo) bool {
	return t == TipoProva || t == TipoAtividade || t == TipoEstudoDirigido
}

// validarParametros checks a draft request against the ceilings of the Config.
func (c Config) validarParametros(p Parametros) error {
	if len(p.Questoes) == 0 || len(p.Questoes) > maxGrupos {
		return ErrDadosInvalidos
	}
	total := 0
	for _, g := range p.Questoes {
		if g.Quantidade < 1 || g.Quantidade > c.MaxQuestoes || !pontosValidos(g.Pontos, c.MaxPontos) {
			return ErrDadosInvalidos
		}
		total += g.Quantidade
		switch g.Tipo {
		case Objetiva:
			if g.Alternativas < 2 || g.Alternativas > c.MaxAlternativas {
				return ErrDadosInvalidos
			}
		case Discursiva:
			if g.Alternativas != 0 {
				return ErrDadosInvalidos
			}
		default:
			return ErrDadosInvalidos
		}
	}
	if total > c.MaxQuestoes {
		return ErrDadosInvalidos
	}
	return nil
}

// validarQuestao checks the shape of one question by format and returns it
// normalized (trimmed text, nil alternatives on a discursive question).
func (c Config) validarQuestao(q Questao) (Questao, error) {
	enunciado, ok := texto(q.Enunciado, maxEnunciado, true)
	if !ok || !pontosValidos(q.Pontos, c.MaxPontos) {
		return Questao{}, ErrDadosInvalidos
	}
	out := Questao{Tipo: q.Tipo, Enunciado: enunciado, Pontos: q.Pontos}
	switch q.Tipo {
	case Objetiva:
		n := len(q.Alternativas)
		if n < 2 || n > c.MaxAlternativas || q.Gabarito == nil || *q.Gabarito < 0 || *q.Gabarito >= n || q.Criterio != "" {
			return Questao{}, ErrDadosInvalidos
		}
		out.Alternativas = make([]string, n)
		for i, a := range q.Alternativas {
			if out.Alternativas[i], ok = texto(a, maxAlternativa, true); !ok {
				return Questao{}, ErrDadosInvalidos
			}
		}
		g := *q.Gabarito
		out.Gabarito = &g
	case Discursiva:
		if len(q.Alternativas) != 0 || q.Gabarito != nil {
			return Questao{}, ErrDadosInvalidos
		}
		if out.Criterio, ok = texto(q.Criterio, maxCriterio, true); !ok {
			return Questao{}, ErrDadosInvalidos
		}
	default:
		return Questao{}, ErrDadosInvalidos
	}
	return out, nil
}

// validarQuestoes checks a whole list (a draft may be empty while edited).
func (c Config) validarQuestoes(qs []Questao) ([]Questao, error) {
	if len(qs) > c.MaxQuestoes {
		return nil, ErrDadosInvalidos
	}
	out := make([]Questao, len(qs))
	for i, q := range qs {
		v, err := c.validarQuestao(q)
		if err != nil {
			return nil, err
		}
		out[i] = v
	}
	return out, nil
}

// lerResultado parses the worker result strictly: exactly one JSON object with
// the known fields only, a model and prompt version (regra 8), and 1..MaxQuestoes
// questions, each valid. The AI text is data: it is stored and shown to the
// professor, never interpreted. The error explains why, for the log only.
func (c Config) lerResultado(raw []byte) (ResultadoDraftExam, []Questao, error) {
	if len(raw) == 0 || len(raw) > maxResultado {
		return ResultadoDraftExam{}, nil, errors.New("resultado vazio ou grande demais")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var r ResultadoDraftExam
	if err := dec.Decode(&r); err != nil {
		// Fixed reason: the decoder error may echo AI text (an unknown field name).
		return ResultadoDraftExam{}, nil, errors.New("resultado fora do formato")
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return ResultadoDraftExam{}, nil, errors.New("resultado com conteúdo depois do objeto")
	}
	var ok bool
	if r.Modelo, ok = texto(r.Modelo, maxModelo, false); !ok {
		return ResultadoDraftExam{}, nil, errors.New("resultado sem modelo válido")
	}
	if r.VersaoPrompt, ok = texto(r.VersaoPrompt, maxVersaoPrompt, false); !ok {
		return ResultadoDraftExam{}, nil, errors.New("resultado sem versão de prompt válida")
	}
	if len(r.Questoes) == 0 || len(r.Questoes) > c.MaxQuestoes {
		return ResultadoDraftExam{}, nil, fmt.Errorf("resultado com %d questões", len(r.Questoes))
	}
	qs := make([]Questao, len(r.Questoes))
	for i, q := range r.Questoes {
		v, err := c.validarQuestao(Questao(q))
		if err != nil {
			return ResultadoDraftExam{}, nil, fmt.Errorf("questão %d inválida", i+1)
		}
		qs[i] = v
	}
	return r, qs, nil
}
