package runner

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/nex-harness/nex/pkg/acp"
	"github.com/nex-harness/nex/pkg/ai"
	"github.com/nex-harness/nex/pkg/harness/tools"
	"github.com/nex-harness/nex/pkg/protocol"
	"github.com/nex-harness/nex/pkg/store"
)

func inferImageDriverAndDefaultModel(idOrDriver, baseURL string) (ai.ImageDriver, string) {
	key := strings.ToLower(strings.TrimSpace(idOrDriver))
	url := strings.ToLower(strings.TrimSpace(baseURL))
	switch {
	case key == string(ai.ImageDriverOpenRouter) || strings.Contains(key, "openrouter") || strings.Contains(url, "openrouter.ai"):
		return ai.ImageDriverOpenRouter, "google/gemini-2.5-flash-image"
	case key == string(ai.ImageDriverXAI) || strings.Contains(key, "xai") || strings.Contains(key, "grok") || strings.Contains(url, "api.x.ai"):
		return ai.ImageDriverXAI, "grok-2-image"
	case key == string(ai.ImageDriverMiniMax) || strings.Contains(key, "minimax") || strings.Contains(url, "minimax"):
		return ai.ImageDriverMiniMax, "image-01"
	default:
		return ai.ImageDriverOpenAI, "gpt-image-1"
	}
}

type acpImageCandidate struct {
	AgentID string
	Runners []string
	Local   bool
}

func isACPImageAgentEnabled(prefs store.UserPreferences, agentID string) bool {
	id := strings.ToLower(strings.TrimSpace(agentID))
	if !acp.ValidAgent(id) {
		return false
	}
	if prefs.ImageACPAgents != nil {
		if v, ok := prefs.ImageACPAgents[id]; ok {
			return v
		}
	}
	return acp.SupportsBuiltinImageGen(id)
}

func (n *Node) availableACPImageAgents(ctx context.Context, prefs store.UserPreferences) []acpImageCandidate {
	if n == nil {
		return nil
	}
	agentRunners := make(map[string][]string)

	n.mu.Lock()
	avail := n.acpAvailability
	n.mu.Unlock()

	if avail != nil {
		for rid, ids := range avail {
			for _, id := range ids {
				clean := strings.ToLower(strings.TrimSpace(id))
				if !acp.ValidAgent(clean) {
					continue
				}
				agentRunners[clean] = append(agentRunners[clean], rid)
			}
		}
	}

	// Always include locally enabled ACP agents so standalone / offline runners work too.
	if n.store != nil {
		if raw, err := n.store.GetKVSetting(ctx, localACPKey); err == nil && strings.TrimSpace(raw) != "" {
			var configs []acp.Config
			if json.Unmarshal([]byte(raw), &configs) == nil {
				for _, c := range configs {
					if c.RunnerID != n.cfg.RunnerID || !c.Enabled || !acp.ValidAgent(c.AgentID) {
						continue
					}
					clean := strings.ToLower(strings.TrimSpace(c.AgentID))
					found := false
					for _, rid := range agentRunners[clean] {
						if rid == n.cfg.RunnerID {
							found = true
							break
						}
					}
					if !found && n.cfg.RunnerID != "" {
						agentRunners[clean] = append(agentRunners[clean], n.cfg.RunnerID)
					} else if n.cfg.RunnerID == "" && len(agentRunners[clean]) == 0 {
						agentRunners[clean] = []string{"local"}
					}
				}
			}
		}
	}

	if len(agentRunners) == 0 {
		return nil
	}

	orderedIDs := make([]string, 0, len(agentRunners))
	seen := make(map[string]bool, len(agentRunners))
	for _, id := range acp.BuiltinImageAgentOrder {
		if _, ok := agentRunners[id]; ok && isACPImageAgentEnabled(prefs, id) {
			orderedIDs = append(orderedIDs, id)
			seen[id] = true
		}
	}
	var rest []string
	for id := range agentRunners {
		if seen[id] || !isACPImageAgentEnabled(prefs, id) {
			continue
		}
		rest = append(rest, id)
	}
	sort.Strings(rest)
	orderedIDs = append(orderedIDs, rest...)

	out := make([]acpImageCandidate, 0, len(orderedIDs))
	for _, id := range orderedIDs {
		runners := agentRunners[id]
		sort.Strings(runners)
		runners = localFirstRunnerIDs(n.cfg.RunnerID, runners)
		_, isLocal := n.acpAgentConfig(ctx, id)
		out = append(out, acpImageCandidate{
			AgentID: id,
			Runners: runners,
			Local:   isLocal,
		})
	}
	return out
}

// acpImageProvider implements ai.ImageProvider by executing a one-shot ACP session
// locally when the target ACP agent is enabled on this Runner, or relaying over
// Server Runner RPC (protocol.TypeACPImageGen) when it lives on another online Runner.
type acpImageProvider struct {
	node    *Node
	agentID string
}

func (p *acpImageProvider) GenerateImages(ctx context.Context, req *ai.ImageRequest) (*ai.ImageResponse, error) {
	if req == nil {
		return nil, fmt.Errorf("image request is nil")
	}
	var texts []string
	var refImgs []acp.ImageInput
	var rpcRefs []protocol.ACPImageData
	for _, b := range req.Input {
		switch b.Type {
		case ai.BlockText:
			if strings.TrimSpace(b.Text) != "" {
				texts = append(texts, b.Text)
			}
		case ai.BlockImage:
			if b.DataB64 != "" {
				raw, decErr := base64.StdEncoding.DecodeString(b.DataB64)
				if decErr != nil {
					return &ai.ImageResponse{
						Provider:     "acp:" + p.agentID,
						Model:        req.Model,
						StopReason:   "error",
						ErrorMessage: fmt.Sprintf("invalid reference image base64: %v", decErr),
					}, nil
				}
				mime := strings.TrimSpace(b.MimeType)
				if mime == "" {
					mime = "image/png"
				}
				refImgs = append(refImgs, acp.ImageInput{Data: raw, MimeType: mime})
				rpcRefs = append(rpcRefs, protocol.ACPImageData{DataB64: b.DataB64, MimeType: mime})
			}
		}
	}
	prompt := strings.TrimSpace(strings.Join(texts, "\n"))
	if prompt == "" {
		return &ai.ImageResponse{
			Provider:     "acp:" + p.agentID,
			Model:        req.Model,
			StopReason:   "error",
			ErrorMessage: "image prompt is required",
		}, nil
	}

	modelID := strings.TrimSpace(req.Model)
	if modelID == "" {
		modelID = acp.ImageModelID(p.agentID)
	}

	// 1. Prefer executing locally if this Runner has the ACP agent enabled.
	if cfg, ok := p.node.acpAgentConfig(ctx, p.agentID); ok {
		res, err := acp.GenerateImage(ctx, acp.ImageGenOptions{
			AgentID:     p.agentID,
			Command:     cfg.Command,
			Prompt:      prompt,
			RefImages:   refImgs,
			Size:        req.Size,
			AspectRatio: req.AspectRatio,
			Quality:     req.Quality,
			Count:       req.Count,
		})
		if err != nil {
			stopReason := "error"
			if ctx.Err() != nil {
				stopReason = "aborted"
			}
			return &ai.ImageResponse{
				Provider:     "acp:" + p.agentID,
				Model:        modelID,
				StopReason:   stopReason,
				ErrorMessage: err.Error(),
			}, nil
		}
		var out []ai.ContentBlock
		for _, img := range res.Images {
			out = append(out, ai.ImageBase64Block(img.MimeType, base64.StdEncoding.EncodeToString(img.Data)))
		}
		for _, note := range res.Notes {
			if strings.TrimSpace(note) != "" {
				out = append(out, ai.TextBlock(note))
			}
		}
		return &ai.ImageResponse{
			Provider:   "acp:" + p.agentID,
			Model:      modelID,
			Output:     out,
			StopReason: "stop",
		}, nil
	}

	// 2. Otherwise relay through Server to an online Runner where this ACP agent is enabled.
	if !p.node.IsOnline() {
		return &ai.ImageResponse{
			Provider:     "acp:" + p.agentID,
			Model:        modelID,
			StopReason:   "error",
			ErrorMessage: fmt.Sprintf("ACP image agent %q is not enabled locally and runner is offline", p.agentID),
		}, nil
	}
	env, err := protocol.NewEnvelope(protocol.TypeACPImageGen, protocol.ACPImageGenPayload{
		AgentID:     p.agentID,
		Prompt:      prompt,
		RefImages:   rpcRefs,
		Size:        req.Size,
		AspectRatio: req.AspectRatio,
		Quality:     req.Quality,
		Count:       req.Count,
	})
	if err != nil {
		return nil, err
	}
	reply, err := p.node.CallServerRPC(ctx, env, 180*time.Second)
	if err != nil {
		stopReason := "error"
		if ctx.Err() != nil {
			stopReason = "aborted"
		}
		return &ai.ImageResponse{
			Provider:     "acp:" + p.agentID,
			Model:        modelID,
			StopReason:   stopReason,
			ErrorMessage: fmt.Sprintf("relay ACP image generation (%s): %v", p.agentID, err),
		}, nil
	}
	var rpcRes protocol.ACPImageGenResult
	if err := json.Unmarshal(reply.Payload, &rpcRes); err != nil {
		return &ai.ImageResponse{
			Provider:     "acp:" + p.agentID,
			Model:        modelID,
			StopReason:   "error",
			ErrorMessage: fmt.Sprintf("decode ACP image RPC response: %v", err),
		}, nil
	}
	if rpcRes.Error != "" {
		return &ai.ImageResponse{
			Provider:     "acp:" + p.agentID,
			Model:        modelID,
			StopReason:   "error",
			ErrorMessage: rpcRes.Error,
		}, nil
	}
	var out []ai.ContentBlock
	for _, img := range rpcRes.Images {
		if img.DataB64 == "" {
			continue
		}
		mime := strings.TrimSpace(img.MimeType)
		if mime == "" {
			mime = "image/png"
		}
		out = append(out, ai.ImageBase64Block(mime, img.DataB64))
	}
	for _, note := range rpcRes.Notes {
		if strings.TrimSpace(note) != "" {
			out = append(out, ai.TextBlock(note))
		}
	}
	if len(out) == 0 {
		return &ai.ImageResponse{
			Provider:     "acp:" + p.agentID,
			Model:        modelID,
			StopReason:   "error",
			ErrorMessage: fmt.Sprintf("ACP image agent %q returned no images", p.agentID),
		}, nil
	}
	return &ai.ImageResponse{
		Provider:   "acp:" + p.agentID,
		Model:      modelID,
		Output:     out,
		StopReason: "stop",
	}, nil
}

func newImageProviderFromProfile(prof store.MultimodalProviderProfile, requestedModel string) (ai.ImageProvider, string) {
	driver, defaultModel := inferImageDriverAndDefaultModel(prof.Driver, prof.BaseURL)
	model := strings.TrimSpace(requestedModel)
	if model == "" && len(prof.Models) > 0 {
		model = strings.TrimSpace(prof.Models[0])
	}
	if model == "" {
		model = defaultModel
	}
	return ai.NewImageProvider(driver, ai.ImageProviderConfig{
		ProviderID: prof.ID,
		BaseURL:    strings.TrimSpace(prof.BaseURL),
		APIKey:     strings.TrimSpace(prof.APIKey),
	}), model
}

// listAvailableImageModels builds the catalog of all configured image models (API profiles
// plus enabled ACP virtual image models) with the user's default model marked.
func (n *Node) listAvailableImageModels(ctx context.Context) []tools.ImageModelOption {
	var prefs store.UserPreferences
	hasPrefs := false
	if n != nil && n.store != nil {
		if p, err := n.store.GetUserPreferences(ctx); err == nil {
			prefs = p
			hasPrefs = true
		}
	}

	// Count bare model ID occurrences across API profiles so duplicates are disambiguated
	// using "providerID::modelID".
	modelCounts := make(map[string]int)
	if hasPrefs {
		for _, prof := range prefs.ImageProviders {
			for _, m := range prof.Models {
				cm := strings.TrimSpace(m)
				if cm != "" {
					modelCounts[cm]++
				}
			}
		}
	}

	activePID := strings.TrimSpace(prefs.ActiveImageProviderID)
	activeMID := strings.TrimSpace(prefs.ActiveImageModelID)
	var out []tools.ImageModelOption
	hasDefault := false

	if hasPrefs {
		for _, prof := range prefs.ImageProviders {
			provLabel := strings.TrimSpace(prof.Name)
			if provLabel == "" {
				provLabel = prof.ID
			}
			for _, m := range prof.Models {
				cm := strings.TrimSpace(m)
				if cm == "" {
					continue
				}
				optID := cm
				if modelCounts[cm] > 1 {
					optID = prof.ID + "::" + cm
				}
				isDef := prof.ID == activePID && (activeMID == "" || cm == activeMID || optID == activeMID)
				if isDef && hasDefault {
					isDef = false
				}
				if isDef {
					hasDefault = true
				}
				out = append(out, tools.ImageModelOption{
					ID:         optID,
					ProviderID: prof.ID,
					Provider:   provLabel,
					Default:    isDef,
				})
			}
		}
	}

	acpCands := n.availableACPImageAgents(ctx, prefs)
	for _, cand := range acpCands {
		virtID := acp.ImageModelID(cand.AgentID)
		isDef := !hasDefault && (strings.EqualFold(activePID, virtID) || strings.EqualFold(activeMID, virtID))
		if isDef {
			hasDefault = true
		}
		desc := acp.ImageModelHint(cand.AgentID)
		if len(cand.Runners) > 0 {
			desc = fmt.Sprintf("%s [runners: %s]", desc, strings.Join(cand.Runners, ", "))
		}
		out = append(out, tools.ImageModelOption{
			ID:          virtID,
			ProviderID:  virtID,
			Provider:    acp.ImageModelDisplayName(cand.AgentID, ""),
			Default:     isDef,
			Description: desc,
		})
	}

	// If no explicit default matched an entry in the pool, mark the model that
	// resolveImageProvider(ctx, "") would actually choose.
	if !hasDefault {
		if _, defModel, err := n.resolveImageProvider(ctx, ""); err == nil && defModel != "" {
			marked := false
			for i := range out {
				if strings.EqualFold(out[i].ID, defModel) {
					out[i].Default = true
					marked = true
					break
				}
			}
			if !marked && len(out) == 0 {
				out = append(out, tools.ImageModelOption{
					ID:      defModel,
					Default: true,
				})
			}
		}
	}
	return out
}

// resolveImageProvider resolves an ImageProvider and model ID from UserPreferences,
// enabled ACP image agents, stored providers, or env vars.
func (n *Node) resolveImageProvider(ctx context.Context, requestedModel string) (ai.ImageProvider, string, error) {
	reqModel := strings.TrimSpace(requestedModel)
	var prefs store.UserPreferences
	hasPrefs := false
	if n != nil && n.store != nil {
		if p, err := n.store.GetUserPreferences(ctx); err == nil {
			prefs = p
			hasPrefs = true
		}
	}
	acpCands := n.availableACPImageAgents(ctx, prefs)
	findACPCand := func(agentID string) (acpImageCandidate, bool) {
		for _, c := range acpCands {
			if strings.EqualFold(c.AgentID, agentID) {
				return c, true
			}
		}
		return acpImageCandidate{}, false
	}

	// A. Explicit model request: search across ACP virtual models AND all configured ImageProviders.
	if reqModel != "" {
		if agentID, ok := acp.AgentFromImageModel(reqModel); ok {
			if _, avail := findACPCand(agentID); avail {
				return &acpImageProvider{node: n, agentID: agentID}, acp.ImageModelID(agentID), nil
			}
			return nil, "", fmt.Errorf("ACP image model %q is not enabled or available on any online runner", acp.ImageModelID(agentID))
		}

		if hasPrefs && len(prefs.ImageProviders) > 0 {
			// 1. Exact "providerID::modelID" match.
			if sep := strings.Index(reqModel, "::"); sep > 0 {
				wantPID := strings.TrimSpace(reqModel[:sep])
				wantMID := strings.TrimSpace(reqModel[sep+2:])
				for _, prof := range prefs.ImageProviders {
					if prof.ID == wantPID {
						prov, resolvedModel := newImageProviderFromProfile(prof, wantMID)
						return prov, resolvedModel, nil
					}
				}
			}
			// 2. Match bare model ID across all profiles (active profile first).
			activePID := strings.TrimSpace(prefs.ActiveImageProviderID)
			for pass := 0; pass < 2; pass++ {
				for _, prof := range prefs.ImageProviders {
					isActive := prof.ID == activePID
					if (pass == 0 && !isActive) || (pass == 1 && isActive) {
						continue
					}
					for _, m := range prof.Models {
						if strings.EqualFold(strings.TrimSpace(m), reqModel) {
							prov, resolvedModel := newImageProviderFromProfile(prof, strings.TrimSpace(m))
							return prov, resolvedModel, nil
						}
					}
				}
			}
		}
	}

	// B. Resolve default (or ad-hoc override on default HTTP provider).
	effectiveModel := reqModel
	if effectiveModel == "" && hasPrefs {
		effectiveModel = strings.TrimSpace(prefs.ImageModelID)
	}
	if effectiveModel == "" {
		effectiveModel = strings.TrimSpace(os.Getenv("NEX_IMAGE_MODEL"))
	}

	// B0. Default explicitly points to an ACP virtual model (e.g. active_image_provider_id = "acp:agy").
	if hasPrefs && reqModel == "" {
		if agentID, ok := acp.AgentFromImageModel(prefs.ActiveImageProviderID); ok {
			if _, avail := findACPCand(agentID); avail {
				return &acpImageProvider{node: n, agentID: agentID}, acp.ImageModelID(agentID), nil
			}
		}
		if agentID, ok := acp.AgentFromImageModel(prefs.ActiveImageModelID); ok {
			if _, avail := findACPCand(agentID); avail {
				return &acpImageProvider{node: n, agentID: agentID}, acp.ImageModelID(agentID), nil
			}
		}
	}

	// B1. Active profile from multi-provider ImageProviders list.
	if hasPrefs && len(prefs.ImageProviders) > 0 && strings.TrimSpace(prefs.ActiveImageProviderID) != "" {
		activePID := strings.TrimSpace(prefs.ActiveImageProviderID)
		for _, prof := range prefs.ImageProviders {
			if prof.ID != activePID {
				continue
			}
			model := reqModel
			if model == "" {
				model = strings.TrimSpace(prefs.ActiveImageModelID)
			}
			if model == "" {
				model = effectiveModel
			}
			prov, resolvedModel := newImageProviderFromProfile(prof, model)
			return prov, resolvedModel, nil
		}
	}

	// B1b. First configured profile in ImageProviders when no active profile matched.
	if hasPrefs && len(prefs.ImageProviders) > 0 {
		model := reqModel
		if model == "" {
			model = effectiveModel
		}
		prov, resolvedModel := newImageProviderFromProfile(prefs.ImageProviders[0], model)
		return prov, resolvedModel, nil
	}

	// B2. Standalone image configuration from UserPreferences.
	if hasPrefs && (prefs.ImageMode == "standalone" || (prefs.ImageMode == "" && strings.TrimSpace(prefs.ImageBaseURL) != "")) {
		driver, defaultModel := inferImageDriverAndDefaultModel(prefs.ImageDriver, prefs.ImageBaseURL)
		model := effectiveModel
		if model == "" {
			model = defaultModel
		}
		return ai.NewImageProvider(driver, ai.ImageProviderConfig{
			ProviderID: string(driver),
			BaseURL:    strings.TrimSpace(prefs.ImageBaseURL),
			APIKey:     strings.TrimSpace(prefs.ImageAPIKey),
		}), model, nil
	}

	// B3. Stored providers (explicit ImageProviderID first, then auto-detect OpenRouter -> OpenAI -> xAI/Grok -> MiniMax).
	if n != nil && n.store != nil {
		if providers, err := n.store.ListProviders(ctx); err == nil {
			prefProviderID := strings.TrimSpace(prefs.ImageProviderID)
			if prefProviderID != "" {
				for _, p := range providers {
					if !p.Enabled || p.ID != prefProviderID || strings.TrimSpace(p.APIKey) == "" {
						continue
					}
					driverKey := strings.TrimSpace(prefs.ImageDriver)
					if driverKey == "" {
						driverKey = p.ID
					}
					driver, defaultModel := inferImageDriverAndDefaultModel(driverKey, p.BaseURL)
					model := effectiveModel
					if model == "" {
						model = defaultModel
					}
					return ai.NewImageProvider(driver, ai.ImageProviderConfig{
						ProviderID: p.ID,
						BaseURL:    p.BaseURL,
						APIKey:     p.APIKey,
					}), model, nil
				}
			}

			// Auto-detect priority: OpenRouter -> OpenAI -> xAI/Grok -> MiniMax
			for _, match := range []ai.ImageDriver{
				ai.ImageDriverOpenRouter,
				ai.ImageDriverOpenAI,
				ai.ImageDriverXAI,
				ai.ImageDriverMiniMax,
			} {
				for _, p := range providers {
					if !p.Enabled || strings.TrimSpace(p.APIKey) == "" {
						continue
					}
					idLower := strings.ToLower(p.ID)
					urlLower := strings.ToLower(p.BaseURL)
					matched := false
					switch match {
					case ai.ImageDriverOpenRouter:
						matched = strings.Contains(idLower, "openrouter") || strings.Contains(urlLower, "openrouter.ai")
					case ai.ImageDriverOpenAI:
						matched = idLower == "openai" || strings.Contains(urlLower, "api.openai.com")
					case ai.ImageDriverXAI:
						matched = strings.Contains(idLower, "xai") || strings.Contains(idLower, "grok") || strings.Contains(urlLower, "api.x.ai")
					case ai.ImageDriverMiniMax:
						matched = strings.Contains(idLower, "minimax") || strings.Contains(urlLower, "minimax")
					}
					if matched {
						_, defaultModel := inferImageDriverAndDefaultModel(string(match), p.BaseURL)
						model := effectiveModel
						if model == "" {
							model = defaultModel
						}
						return ai.NewImageProvider(match, ai.ImageProviderConfig{
							ProviderID: p.ID,
							BaseURL:    p.BaseURL,
							APIKey:     p.APIKey,
						}), model, nil
					}
				}
			}
		}
	}

	// B4. Environment variable fallbacks.
	if key := strings.TrimSpace(os.Getenv("OPENROUTER_API_KEY")); key != "" {
		model := effectiveModel
		if model == "" {
			model = "google/gemini-2.5-flash-image"
		}
		return ai.NewOpenRouterImagesProvider(ai.ImageProviderConfig{ProviderID: "openrouter", APIKey: key}), model, nil
	}
	if key := strings.TrimSpace(os.Getenv("OPENAI_API_KEY")); key != "" {
		model := effectiveModel
		if model == "" {
			model = "gpt-image-1"
		}
		return ai.NewOpenAIImagesProvider(ai.ImageProviderConfig{ProviderID: "openai", APIKey: key}), model, nil
	}
	if key := strings.TrimSpace(os.Getenv("XAI_API_KEY")); key != "" {
		model := effectiveModel
		if model == "" {
			model = "grok-2-image"
		}
		return ai.NewXAIImagesProvider(ai.ImageProviderConfig{ProviderID: "xai", APIKey: key}), model, nil
	}
	if key := strings.TrimSpace(os.Getenv("MINIMAX_API_KEY")); key != "" {
		model := effectiveModel
		if model == "" {
			model = "image-01"
		}
		return ai.NewMiniMaxImagesProvider(ai.ImageProviderConfig{ProviderID: "minimax", APIKey: key}), model, nil
	}

	// B5. Fallback to first available enabled ACP image agent when no HTTP image provider is configured.
	if reqModel == "" && len(acpCands) > 0 {
		return &acpImageProvider{node: n, agentID: acpCands[0].AgentID}, acp.ImageModelID(acpCands[0].AgentID), nil
	}

	if reqModel != "" {
		return nil, "", fmt.Errorf("image model %q not found in configured image providers or enabled ACP image agents", reqModel)
	}
	return nil, "", fmt.Errorf("no image generation provider configured (configure in Settings → Providers & Models → Image Generation, enable an image-capable ACP agent, or set OPENROUTER_API_KEY / OPENAI_API_KEY / XAI_API_KEY / MINIMAX_API_KEY)")
}

// resolveClassifierProvider resolves a TypeSafe System One (Jev) ClassifierProvider and default model ID.
func (n *Node) resolveClassifierProvider(ctx context.Context, requestedModel string) (ai.ClassifierProvider, string, error) {
	reqModel := strings.TrimSpace(requestedModel)
	var prefs store.UserPreferences
	hasPrefs := false
	if n != nil && n.store != nil {
		if p, err := n.store.GetUserPreferences(ctx); err == nil {
			prefs = p
			hasPrefs = true
			if reqModel == "" {
				reqModel = strings.TrimSpace(prefs.ClassifierModelID)
			}
		}
	}
	if reqModel == "" {
		reqModel = strings.TrimSpace(os.Getenv("NEX_CLASSIFIER_MODEL"))
	}

	// 0. Active profile from multi-provider ClassifierProviders list
	if hasPrefs && len(prefs.ClassifierProviders) > 0 && strings.TrimSpace(prefs.ActiveClassifierProviderID) != "" {
		activePID := strings.TrimSpace(prefs.ActiveClassifierProviderID)
		for _, prof := range prefs.ClassifierProviders {
			if prof.ID != activePID {
				continue
			}
			baseURL := strings.TrimSpace(prof.BaseURL)
			imgMode := ai.ClassifierImageAssets
			defaultModel := "jev-latest"
			if prof.Driver == "openrouter_system_one" || strings.Contains(strings.ToLower(baseURL), "openrouter.ai") {
				imgMode = ai.ClassifierImageStateImageURL
				defaultModel = "typesafe/jev-1.14"
				if baseURL == "" {
					baseURL = "https://openrouter.ai/api/v1"
				}
			} else if baseURL == "" {
				baseURL = "https://api.typesafe.ai/v1"
			}
			model := reqModel
			if model == "" {
				model = strings.TrimSpace(prefs.ActiveClassifierModelID)
			}
			if model == "" && len(prof.Models) > 0 {
				model = strings.TrimSpace(prof.Models[0])
			}
			if model == "" {
				model = defaultModel
			}
			return ai.NewSystemOneClassifierProvider(ai.SystemOneConfig{
				ProviderID: prof.ID,
				BaseURL:    baseURL,
				APIKey:     strings.TrimSpace(prof.APIKey),
				ImageMode:  imgMode,
			}), model, nil
		}
	}

	// 1. Standalone classifier configuration from UserPreferences
	if hasPrefs && (prefs.ClassifierMode == "standalone" || (prefs.ClassifierMode == "" && strings.TrimSpace(prefs.ClassifierBaseURL) != "")) {
		baseURL := strings.TrimSpace(prefs.ClassifierBaseURL)
		imgMode := ai.ClassifierImageAssets
		defaultModel := "jev-latest"
		if prefs.ClassifierDriver == "openrouter_system_one" || strings.Contains(strings.ToLower(baseURL), "openrouter.ai") {
			imgMode = ai.ClassifierImageStateImageURL
			defaultModel = "typesafe/jev-1.14"
			if baseURL == "" {
				baseURL = "https://openrouter.ai/api/v1"
			}
		} else if baseURL == "" {
			baseURL = "https://api.typesafe.ai/v1"
		}
		model := reqModel
		if model == "" {
			model = defaultModel
		}
		apiKey := strings.TrimSpace(prefs.ClassifierAPIKey)
		if apiKey == "" {
			apiKey = strings.TrimSpace(os.Getenv("NEX_CLASSIFIER_API_KEY"))
		}
		return ai.NewSystemOneClassifierProvider(ai.SystemOneConfig{
			ProviderID: "custom-classifier",
			BaseURL:    baseURL,
			APIKey:     apiKey,
			ImageMode:  imgMode,
		}), model, nil
	}

	// 2. Explicit UserPreferences.ClassifierProviderID
	if hasPrefs && strings.TrimSpace(prefs.ClassifierProviderID) != "" && n != nil && n.store != nil {
		prefProviderID := strings.TrimSpace(prefs.ClassifierProviderID)
		if providers, err := n.store.ListProviders(ctx); err == nil {
			for _, p := range providers {
				if !p.Enabled || p.ID != prefProviderID || strings.TrimSpace(p.APIKey) == "" {
					continue
				}
				idLower := strings.ToLower(p.ID)
				urlLower := strings.ToLower(p.BaseURL)
				imgMode := ai.ClassifierImageAssets
				defaultModel := "jev-latest"
				if prefs.ClassifierDriver == "openrouter_system_one" || strings.Contains(idLower, "openrouter") || strings.Contains(urlLower, "openrouter.ai") {
					imgMode = ai.ClassifierImageStateImageURL
					defaultModel = "typesafe/jev-1.14"
				}
				model := reqModel
				if model == "" {
					model = defaultModel
				}
				return ai.NewSystemOneClassifierProvider(ai.SystemOneConfig{
					ProviderID: p.ID,
					BaseURL:    p.BaseURL,
					APIKey:     p.APIKey,
					ImageMode:  imgMode,
				}), model, nil
			}
		}
	}

	if key := strings.TrimSpace(os.Getenv("TYPESAFE_API_KEY")); key != "" {
		model := reqModel
		if model == "" {
			model = "jev-latest"
		}
		return ai.NewSystemOneClassifierProvider(ai.SystemOneConfig{
			ProviderID: "typesafe",
			BaseURL:    strings.TrimSpace(os.Getenv("TYPESAFE_BASE_URL")),
			APIKey:     key,
			ImageMode:  ai.ClassifierImageAssets,
		}), model, nil
	}

	if baseURL := strings.TrimSpace(os.Getenv("NEX_CLASSIFIER_BASE_URL")); baseURL != "" {
		model := reqModel
		if model == "" {
			model = "jev-latest"
		}
		return ai.NewSystemOneClassifierProvider(ai.SystemOneConfig{
			ProviderID: "custom-classifier",
			BaseURL:    baseURL,
			APIKey:     strings.TrimSpace(os.Getenv("NEX_CLASSIFIER_API_KEY")),
		}), model, nil
	}

	if n != nil && n.store != nil {
		if providers, err := n.store.ListProviders(ctx); err == nil {
			for _, p := range providers {
				if !p.Enabled || strings.TrimSpace(p.APIKey) == "" {
					continue
				}
				idLower := strings.ToLower(p.ID)
				urlLower := strings.ToLower(p.BaseURL)
				if strings.Contains(idLower, "typesafe") || strings.Contains(urlLower, "typesafe.ai") {
					model := reqModel
					if model == "" {
						model = "jev-latest"
					}
					return ai.NewSystemOneClassifierProvider(ai.SystemOneConfig{
						ProviderID: p.ID,
						BaseURL:    p.BaseURL,
						APIKey:     p.APIKey,
						ImageMode:  ai.ClassifierImageAssets,
					}), model, nil
				}
				if strings.Contains(idLower, "openrouter") || strings.Contains(urlLower, "openrouter.ai") {
					model := reqModel
					if model == "" {
						model = "typesafe/jev-1.14"
					}
					return ai.NewSystemOneClassifierProvider(ai.SystemOneConfig{
						ProviderID: p.ID,
						BaseURL:    p.BaseURL,
						APIKey:     p.APIKey,
						ImageMode:  ai.ClassifierImageStateImageURL,
					}), model, nil
				}
			}
		}
	}

	if key := strings.TrimSpace(os.Getenv("OPENROUTER_API_KEY")); key != "" {
		model := reqModel
		if model == "" {
			model = "typesafe/jev-1.14"
		}
		return ai.NewSystemOneClassifierProvider(ai.SystemOneConfig{
			ProviderID: "openrouter",
			BaseURL:    "https://openrouter.ai/api/v1",
			APIKey:     key,
			ImageMode:  ai.ClassifierImageStateImageURL,
		}), model, nil
	}

	return nil, "", fmt.Errorf("no classifier provider configured (configure in Settings → Providers & Models → Classifier (Jev), or set TYPESAFE_API_KEY / NEX_CLASSIFIER_BASE_URL / OPENROUTER_API_KEY)")
}
