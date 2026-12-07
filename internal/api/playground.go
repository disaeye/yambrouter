package api

import (
	"net/http"
	"time"

	"github.com/yambrouter/yambrouter/internal/model"
)

// PlaygroundKeyName is the fixed name of the gateway key the console's chat
// playground runs on.
//
// The playground is a real downstream consumer, so its requests must carry a
// real gateway key like any other client. Asking the operator to create and
// paste one turned a chat page into a setup task; instead the console asks the
// gateway for this well-known key and receives the raw value, which is exactly
// the power an admin token already has through POST /api/v1/keys.
const PlaygroundKeyName = "对话调试台"

// EnsurePlaygroundKey returns the playground's gateway key, creating it on
// first use.
//
// A disabled key is reported as-is rather than silently re-enabled: disabling
// it is how an operator turns the playground off, and the console surfaces the
// state instead of overriding the decision.
func (a *AdminHandler) EnsurePlaygroundKey(w http.ResponseWriter, r *http.Request) {
	keys, err := a.store.ListApiKeys()
	if err != nil {
		jsonError(w, err.Error(), http.StatusInternalServerError)
		return
	}
	for _, k := range keys {
		if k.Name != PlaygroundKeyName {
			continue
		}
		jsonResponse(w, map[string]interface{}{
			"id":      k.ID,
			"name":    k.Name,
			"key":     k.Key,
			"status":  k.Status,
			"created": false,
		})
		return
	}

	rawKey := "sk-yamb-" + generateRandomString(32)
	apiKey := model.ApiKey{
		Name:       PlaygroundKeyName,
		Key:        rawKey,
		Role:       "standard",
		Models:     "*",
		TokenQuota: 0,
		Status:     "active",
		CreatedAt:  time.Now(),
	}
	if err := a.store.CreateApiKey(&apiKey); err != nil {
		jsonError(w, err.Error(), http.StatusInternalServerError)
		return
	}
	jsonResponse(w, map[string]interface{}{
		"id":      apiKey.ID,
		"name":    apiKey.Name,
		"key":     rawKey,
		"status":  apiKey.Status,
		"created": true,
	})
}
