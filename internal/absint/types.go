package absint

import "time"

// Finding kind identifiers emitted by the symbolic cost & strictness abstract interpreter.
const (
	KindQuadraticFold          = "quadratic_fold"
	KindRecursiveQuadratic     = "recursive_quadratic"
	KindExponentialRecursion   = "exponential_recursion"
	KindNestedLinearScan       = "nested_linear_scan"
	KindThunkTower             = "thunk_tower"
	KindCrossFileSuperlinear   = "cross_file_superlinear"
	KindNixOSUnconditionalEval = "nixos_unconditional_eval"
	KindNixOSMkMergeLoop       = "nixos_mkmerge_loop"
	KindNixOSSubmoduleFanout   = "nixos_submodule_fanout"
)

// Finding describes a statically inferred asymptotic cost or strictness hazard.
type Finding struct {
	File         string   `json:"file"`
	Line         int      `json:"line"`
	Col          int      `json:"col"`
	FunctionName string   `json:"function_name"`
	Kind         string   `json:"kind"`
	BigO         string   `json:"big_o"`
	Polynomial   string   `json:"polynomial"`
	CallChain    []string `json:"call_chain,omitempty"`
	Explanation  string   `json:"explanation"`
	Suggestion   string   `json:"suggestion"`
}

// FunctionSummary records the inferred symbolic cost of an analyzed function.
type FunctionSummary struct {
	Name           string   `json:"name"`
	File           string   `json:"file,omitempty"`
	Line           int      `json:"line"`
	Col            int      `json:"col"`
	BigO           string   `json:"big_o"`
	Polynomial     string   `json:"polynomial"`
	Cost           Poly     `json:"-"`
	Arity          int      `json:"arity,omitempty"`
	ParamSensitive bool     `json:"param_sensitive,omitempty"`
	CallChain      []string `json:"call_chain,omitempty"`
}

// FileCostReport summarizes symbolic cost analysis for a single Nix file or expression.
type FileCostReport struct {
	File        string            `json:"file"`
	ParseErrors int               `json:"parse_errors"`
	TotalCost   Poly              `json:"-"`
	BigO        string            `json:"big_o"`
	Polynomial  string            `json:"polynomial"`
	Functions   []FunctionSummary `json:"functions,omitempty"`
	Findings    []Finding         `json:"findings"`
}

// Report aggregates symbolic cost analysis across one or more Nix files/paths.
type Report struct {
	FilesScanned int              `json:"files_scanned"`
	BytesScanned int64            `json:"bytes_scanned"`
	ParseErrors  int              `json:"parse_errors"`
	Duration     time.Duration    `json:"duration_ns"`
	Files        []FileCostReport `json:"files,omitempty"`
	Findings     []Finding        `json:"findings"`
}
