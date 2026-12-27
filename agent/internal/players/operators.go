package players

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"slices"
	"strings"

	"github.com/GameplanePanel/gameplane/agent/internal/caps"
	"github.com/GameplanePanel/gameplane/agent/internal/files"
	"github.com/GameplanePanel/gameplane/agent/internal/httpjson"
)

const maxOperatorsBytes = 1 << 20

// Operator is the public identity of a configured operator. Every other key
// of the source file, such as a permission level, stays in that file.
type Operator struct {
	Name string `json:"name"`
	UUID string `json:"uuid,omitempty"`
}

func (h *handler) capabilities() Capabilities {
	capabilities := h.cmdr.Capabilities()
	capabilities.Operators = h.operatorList != nil
	return capabilities
}

func (h *handler) operators(w http.ResponseWriter, _ *http.Request) {
	if h.operatorList == nil {
		http.Error(w, "operator list unsupported", http.StatusNotImplemented)
		return
	}
	operators, err := readOperators(h.dataRoot, *h.operatorList)
	if err != nil {
		slog.Warn("read operator list", "err", err)
		http.Error(w, "operator list unavailable", http.StatusBadGateway)
		return
	}
	httpjson.Write(w, http.StatusOK, operators)
}

// operatorList returns the module's declared list, or the one of Minecraft
// Java for modules older than spec.capabilities.players.operators.
func operatorList(game string, actions *caps.PlayerActions) *caps.OperatorList {
	list := caps.OperatorList{File: "ops.json"}
	if actions != nil && actions.Operators != nil && actions.Operators.File != "" {
		list = *actions.Operators
	} else if game != "minecraft-java" {
		return nil
	}
	if list.NameKey == "" {
		list.NameKey = "name"
	}
	if list.IDKey == "" {
		list.IDKey = "uuid"
	}
	return &list
}

func readOperators(root string, list caps.OperatorList) ([]Operator, error) {
	// The module names this path. Never accept a file path from callers.
	f, err := files.OpenRegularFile(root, list.File)
	if errors.Is(err, os.ErrNotExist) {
		return []Operator{}, nil
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, maxOperatorsBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxOperatorsBytes {
		return nil, errors.New("operator list exceeds size limit")
	}
	var rows []map[string]json.RawMessage
	if err := json.Unmarshal(data, &rows); err != nil {
		return nil, err
	}
	if rows == nil {
		return nil, errors.New("operator list must be an array")
	}
	operators := make([]Operator, 0, len(rows))
	for _, row := range rows {
		var operator Operator
		for key, field := range map[string]*string{list.NameKey: &operator.Name, list.IDKey: &operator.UUID} {
			if raw, ok := row[key]; ok {
				if err := json.Unmarshal(raw, field); err != nil {
					return nil, fmt.Errorf("read operator %s: %w", key, err)
				}
			}
		}
		if strings.TrimSpace(operator.Name) == "" && strings.TrimSpace(operator.UUID) == "" {
			return nil, errors.New("operator has no identity")
		}
		operators = append(operators, operator)
	}
	slices.SortFunc(operators, func(a, b Operator) int {
		if byName := strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)); byName != 0 {
			return byName
		}
		return strings.Compare(a.UUID, b.UUID)
	})
	return operators, nil
}
