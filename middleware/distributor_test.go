package middleware

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	taskdto "github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type streamedBodyStorage struct {
	common.BodyStorage
}

func (streamedBodyStorage) Bytes() ([]byte, error) {
	return nil, errors.New("disk body must be read through readers")
}

func TestJSONModelRoutingUsesReadersForDiskBodies(t *testing.T) {
	previous := common.GetDiskCacheConfig()
	t.Cleanup(func() { common.SetDiskCacheConfig(previous) })
	large := strings.Repeat("image-data", 32<<10)
	prefix := `{"model":"model-a",`
	acrossRead := prefix + strings.Repeat(" ", (64<<10)-len(prefix)-3) + `"\u006d\u006f\u0064\u0065\u006c":"model-b"}`
	for _, disk := range []bool{false, true} {
		storageName := "memory"
		if disk {
			storageName = "file"
		}
		t.Run(storageName, func(t *testing.T) {
			common.SetDiskCacheConfig(common.DiskCacheConfig{Enabled: disk, ThresholdMB: 0, MaxSizeMB: 16, Path: t.TempDir()})
			for _, tt := range []struct {
				name, body, model, group, wantError string
			}{
				{"large body", `{"model":"model-a","group":"g","stream":true,"background":false,"input":"` + large + `"}`, "model-a", "g", ""},
				{"fields after payload", `{"input":"` + large + `","model":"model-a","group":"g"}`, "model-a", "g", ""},
				{"escaped model key", `{"\u006d\u006f\u0064\u0065\u006c":"model-a"}`, "model-a", "", ""},
				{"nested models", `{"model":"model-a","nested":[{"model":"x"},{"model":"y"}],"text":"\"model\":false"}`, "model-a", "", ""},
				{"long unrelated key", `{"` + large + `":"x","model":"model-a"}`, "model-a", "", ""},
				{"duplicate model", `{"model":"model-a","model":"model-b"}`, "", "", "model must be provided once"},
				{"duplicate key across reads", acrossRead, "", "", "model must be provided once"},
				{"wrong model type", `{"model":false}`, "", "", "field model must be a string"},
				{"wrong group type", `{"model":"model-a","group":[]}`, "", "", "field group must be a string"},
				{"trailing JSON", `{"model":"model-a"} {}`, "", "", "invalid JSON request body"},
				{"truncated payload", `{"model":"model-a","input":"` + large, "", "", "invalid JSON request body"},
			} {
				t.Run(tt.name, func(t *testing.T) {
					storage, err := common.CreateBodyStorage([]byte(tt.body))
					require.NoError(t, err)
					t.Cleanup(func() { require.NoError(t, storage.Close()) })
					require.Equal(t, disk, storage.IsDisk())
					c, _ := gin.CreateTestContext(httptest.NewRecorder())
					c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(tt.body))
					c.Request.Header.Set("Content-Type", "application/json")
					if disk {
						c.Set(common.KeyBodyStorage, streamedBodyStorage{storage})
					} else {
						c.Set(common.KeyBodyStorage, storage)
					}
					request, err := getModelFromJSONBody(c)
					if tt.wantError != "" {
						require.EqualError(t, err, tt.wantError)
						return
					}
					require.NoError(t, err)
					assert.Equal(t, tt.model, request.Model)
					assert.Equal(t, tt.group, request.Group)
					if tt.name == "large body" {
						stream, background := jsonBodyBoolFlags(c)
						assert.True(t, stream)
						assert.False(t, background)
					}
					var decoded ModelRequest
					require.NoError(t, common.UnmarshalBodyReusableNoCopy(c, &decoded))
					assert.Equal(t, *request, decoded)
					replayed, err := io.ReadAll(c.Request.Body)
					require.NoError(t, err)
					assert.Equal(t, tt.body, string(replayed))
				})
			}
		})
	}
}

func TestChannelMatchesExpectedTaskPluginUsesGenericChannelSetting(t *testing.T) {
	channel := &model.Channel{Type: constant.ChannelTypeTaskPlugin}
	channel.SetSetting(dto.ChannelSettings{TaskPluginKey: "generic-alpha"})

	assert.True(t, channelMatchesExpectedTaskPlugin(nil, channel, "generic-alpha"))
	assert.False(t, channelMatchesExpectedTaskPlugin(nil, channel, "generic-beta"))
	assert.False(t, channelMatchesExpectedTaskPlugin(nil, channel, ""))
}

func TestChannelMatchesExpectedTaskPluginUsesPinnedLegacyIndex(t *testing.T) {
	registry := jsplugin.NewRegistry()
	alpha, err := registry.Register(distributorTaskPluginSource("legacy-alpha", constant.ChannelTypeKling), jsplugin.Options{})
	require.NoError(t, err)
	pinnedGeneration := registry.Generation()

	require.NoError(t, registry.Unregister("legacy-alpha"))
	_, err = registry.Register(distributorTaskPluginSource("legacy-beta", constant.ChannelTypeKling), jsplugin.Options{})
	require.NoError(t, err)

	c, _ := gin.CreateTestContext(nil)
	c.Set(jsplugin.ContextKeyPinnedPlugin, jsplugin.PinnedPlugin{
		Generation: pinnedGeneration,
		Plugin:     alpha,
	})
	channel := &model.Channel{Type: constant.ChannelTypeKling}

	assert.True(t, channelMatchesExpectedTaskPlugin(c, channel, "legacy-alpha"))
	assert.False(t, channelMatchesExpectedTaskPlugin(c, channel, "legacy-beta"))
	assert.False(t, channelMatchesExpectedTaskPlugin(c, &model.Channel{Type: constant.ChannelTypeJimeng}, "legacy-alpha"))
}

// Two plugins may declare one built-in channel type, each with its own
// models: a channel of the type serves the plugin of the requested model, and
// when both declare it the first in key order runs.
func TestSharedChannelTypeServesEachDeclaringPlugin(t *testing.T) {
	registry := jsplugin.NewRegistry()
	_, err := registry.Register(distributorEndpointPluginSourceWithModels("zhipu-video", constant.ChannelTypeZhipu_v4, "glm-video", "glm-shared"), jsplugin.Options{})
	require.NoError(t, err)
	_, err = registry.Register(distributorEndpointPluginSourceWithModels("zhipu-image", constant.ChannelTypeZhipu_v4, "glm-image", "glm-shared"), jsplugin.Options{})
	require.NoError(t, err)
	generation := registry.Generation()
	require.Empty(t, registry.RoutingErrors())
	channel := &model.Channel{Id: 1, Type: constant.ChannelTypeZhipu_v4}

	for _, testCase := range []struct{ model, plugin string }{
		{model: "glm-video", plugin: "zhipu-video"},
		{model: "glm-image", plugin: "zhipu-image"},
		{model: "glm-shared", plugin: "zhipu-image"},
	} {
		t.Run(testCase.model, func(t *testing.T) {
			candidates := generation.LookupEndpointCandidates("POST", "/v1/responses", testCase.model)
			require.NotEmpty(t, candidates)
			c, _ := gin.CreateTestContext(nil)
			c.Set(jsplugin.ContextKeyPinnedPlugin, jsplugin.PinnedPlugin{Generation: generation, Plugin: candidates[len(candidates)-1].Plugin})
			c.Set(jsplugin.ContextKeyPinnedEndpoint, jsplugin.PinnedEndpoint{
				Generation: generation,
				Plugin:     candidates[len(candidates)-1].Plugin,
				Protocol:   candidates[len(candidates)-1].Protocol,
				Operation:  candidates[len(candidates)-1].Operation,
				Model:      testCase.model,
				Candidates: candidates,
			})
			expected := candidates[len(candidates)-1].Plugin.Meta.Key
			c.Set("expected_task_plugin_key", expected)

			assert.True(t, channelMatchesExpectedTaskPlugin(c, channel, expected))
			require.Nil(t, SetupContextForSelectedChannel(c, channel, testCase.model))
			value, exists := c.Get(jsplugin.ContextKeyPinnedEndpoint)
			require.True(t, exists)
			assert.Equal(t, testCase.plugin, value.(jsplugin.PinnedEndpoint).Plugin.Meta.Key)
		})
	}
}

func TestChannelMatchesExpectedTaskPluginRejectsUnindexedLegacyChannel(t *testing.T) {
	registry := jsplugin.NewRegistry()
	plugin, err := registry.Register(distributorTaskPluginSource("legacy-alpha", constant.ChannelTypeKling), jsplugin.Options{})
	require.NoError(t, err)

	c, _ := gin.CreateTestContext(nil)
	c.Set(jsplugin.ContextKeyPinnedPlugin, jsplugin.PinnedPlugin{
		Generation: registry.Generation(),
		Plugin:     plugin,
	})

	assert.False(t, channelMatchesExpectedTaskPlugin(c, &model.Channel{Type: constant.ChannelTypeJimeng}, "legacy-alpha"))
	assert.False(t, channelMatchesExpectedTaskPlugin(c, &model.Channel{Type: 0}, "legacy-alpha"))
	assert.True(t, channelMatchesExpectedTaskPlugin(c, &model.Channel{Type: constant.ChannelTypeJimeng}, ""))
	assert.False(t, channelMatchesExpectedTaskPlugin(nil, &model.Channel{Type: constant.ChannelTypeKling}, "legacy-alpha"))

	c.Set("expected_task_plugin_key", "legacy-alpha")
	setupErr := SetupContextForSelectedChannel(c, &model.Channel{Type: constant.ChannelTypeJimeng}, "task-model")
	require.NotNil(t, setupErr)
	assert.Contains(t, setupErr.Error(), "does not match")
}

func TestSharedEndpointRebindsToSelectedLegacyProvider(t *testing.T) {
	registry := jsplugin.NewRegistry()
	_, err := registry.Register(distributorEndpointPluginSource("gemini-shared", constant.ChannelTypeGemini), jsplugin.Options{})
	require.NoError(t, err)
	_, err = registry.Register(distributorEndpointPluginSource("vertex-shared", constant.ChannelTypeVertexAi), jsplugin.Options{})
	require.NoError(t, err)
	candidates := registry.Generation().LookupEndpointCandidates("POST", "/v1/responses", "task-model")
	require.Len(t, candidates, 2)

	c, _ := gin.CreateTestContext(nil)
	c.Set(jsplugin.ContextKeyPinnedPlugin, jsplugin.PinnedPlugin{Generation: registry.Generation(), Plugin: candidates[0].Plugin})
	c.Set(jsplugin.ContextKeyPinnedEndpoint, jsplugin.PinnedEndpoint{
		Generation: registry.Generation(),
		Plugin:     candidates[0].Plugin,
		Protocol:   candidates[0].Protocol,
		Operation:  candidates[0].Operation,
		Model:      "task-model",
		Candidates: candidates,
	})
	c.Set("expected_task_plugin_key", candidates[0].Plugin.Meta.Key)

	geminiChannel := &model.Channel{Id: 1, Type: constant.ChannelTypeGemini}
	vertexChannel := &model.Channel{Id: 2, Type: constant.ChannelTypeVertexAi}
	assert.True(t, channelMatchesExpectedTaskPlugin(c, geminiChannel, candidates[0].Plugin.Meta.Key))
	assert.True(t, channelMatchesExpectedTaskPlugin(c, vertexChannel, candidates[0].Plugin.Meta.Key))
	assert.False(t, channelMatchesExpectedTaskPlugin(c, &model.Channel{Type: constant.ChannelTypeKling}, candidates[0].Plugin.Meta.Key))

	require.Nil(t, SetupContextForSelectedChannel(c, vertexChannel, "task-model"))
	pinnedValue, exists := c.Get(jsplugin.ContextKeyPinnedEndpoint)
	require.True(t, exists)
	pinned, ok := pinnedValue.(jsplugin.PinnedEndpoint)
	require.True(t, ok)
	assert.Equal(t, "vertex-shared", pinned.Plugin.Meta.Key)
	assert.Equal(t, "vertex-shared", c.GetString("expected_task_plugin_key"))
	assert.Equal(t, "vertex-shared", c.GetString("task_plugin_key"))
	assert.True(t, channelMatchesExpectedTaskPlugin(c, geminiChannel, "vertex-shared"), "a retry may select another declared provider")
}

func distributorTaskPluginSource(key string, channelType int) string {
	return fmt.Sprintf(`
export const meta = {
  apiVersion: 1,
  key: %q,
  name: %q,
  version: "1.0.0",
  author: {name: "Test"},
  channelTypes: [%d],
  models: ["task-model"],
  fetchMode: "per_task",
};
export function buildSubmitRequest() { return {}; }
export function parseSubmitResponse() { return {taskId: "task"}; }
export function buildQueryRequest() { return {}; }
export function parseTaskResult() { return {status: "SUCCESS"}; }
`, key, key, channelType)
}

func distributorEndpointPluginSource(key string, channelType int) string {
	return distributorEndpointPluginSourceWithModels(key, channelType, "task-model")
}

func distributorEndpointPluginSourceWithModels(key string, channelType int, models ...string) string {
	encoded, _ := common.Marshal(models)
	return fmt.Sprintf(`
export const meta = {
  apiVersion: 1,
  key: %q,
  name: %q,
  version: "1.0.0",
  author: {name: "Test"},
  channelTypes: [%d],
  models: %s,
  fetchMode: "per_task",
  protocols: [{name: "openai_responses", supports: ["stream", "sync", "background"]}],
};
export function buildSubmitRequest() { return {}; }
export function parseSubmitResponse() { return {taskId: "task"}; }
export function buildQueryRequest() { return {}; }
export function parseTaskResult() { return {status: "SUCCESS"}; }
export const protocols = {openai_responses: {
  decodeRequest: function(ctx) { return {kind: "submit", model: ctx.model, requestBody: ctx.body.value}; },
  renderEvents: function() { return {events: [], state: null, done: false}; },
  renderFinal: function() { return {output: []}; },
}};
`, key, key, channelType, encoded)
}

func TestTokenModelLimitAllowsLegacyAliasAndModifierVariant(t *testing.T) {
	aliasOnly := map[string]bool{"claude-3-7-sonnet-thinking": true}
	assert.True(t, TokenModelLimitAllows(aliasOnly, "claude-3-7-sonnet-thinking"))
	assert.False(t, TokenModelLimitAllows(aliasOnly, "claude-3-7-sonnet"))

	baseOnly := map[string]bool{"claude-3-7-sonnet": true}
	assert.True(t, TokenModelLimitAllows(baseOnly, "claude-3-7-sonnet@thinking:on"))
	assert.True(t, TokenModelLimitAllows(baseOnly, "claude-3-7-sonnet-thinking"))

	wildcard := map[string]bool{"gemini-2.5-flash-thinking-*": true}
	assert.True(t, TokenModelLimitAllows(wildcard, "gemini-2.5-flash-thinking-8192"))
}

// /v1/tools/search and /v1/tools/fetch always route and bill by the DeepSeek
// routing names. A model named in the body is ignored: a chat model there
// would price the call at zero tokens.
func TestGetModelRequestAssignsDeepSeekToolRoutingNames(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct{ path, body, want string }{
		{"/v1/tools/search", `{"query":"deepseek","count":3}`, constant.DeepSeekSearchModel},
		{"/v1/tools/fetch", `{"url":"https://example.com/"}`, constant.DeepSeekFetchModel},
		{"/v1/tools/search", `{"query":"deepseek","model":"deepseek-flash"}`, constant.DeepSeekSearchModel},
		{"/v1/tools/fetch", `{"url":"https://example.com/","model":"deepseek-v4-pro"}`, constant.DeepSeekFetchModel},
	} {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(tc.body))
		c.Request.Header.Set("Content-Type", "application/json")
		modelRequest, shouldSelectChannel, err := getModelRequest(c)
		require.NoError(t, err, tc.body)
		assert.True(t, shouldSelectChannel, tc.body)
		assert.Equal(t, tc.want, modelRequest.Model, tc.body)
	}
}

func TestTokenModelLimitAllowsExemptAtNameByFullName(t *testing.T) {
	settings := model_setting.GetGlobalSettings()
	original := append([]string(nil), settings.ThinkingModelBlacklist...)
	t.Cleanup(func() { settings.ThinkingModelBlacklist = original })
	settings.ThinkingModelBlacklist = append(original, "re:.*@sha256:.*")

	fullOnly := map[string]bool{"opaque@sha256:deadbeef": true}
	assert.True(t, TokenModelLimitAllows(fullOnly, "opaque@sha256:deadbeef"))

	baseOnly := map[string]bool{"opaque": true}
	assert.False(t, TokenModelLimitAllows(baseOnly, "opaque@sha256:deadbeef"))
}

func TestDistributeHidesTaskPluginDetailsButLogsDiagnostics(t *testing.T) {
	require.NoError(t, i18n.Init())
	previousCacheEnabled := common.MemoryCacheEnabled
	common.MemoryCacheEnabled = true
	t.Cleanup(func() { common.MemoryCacheEnabled = previousCacheEnabled })

	const group = "private-plugin-error-test-group"
	for _, locale := range []struct{ language, message string }{
		{"en", "No available channel for model task-model under group " + group + ": the model is claimed by a task plugin, which has no enabled channel serving it (distributor)"},
		{"zh-CN", "分组 " + group + " 下模型 task-model 无可用渠道：该模型由任务插件认领，但当前没有启用的渠道可服务此模型（distributor）"},
		{"zh-TW", "分組 " + group + " 下模型 task-model 無可用管道：該模型由任務插件認領，但目前沒有啟用的管道可服務此模型（distributor）"},
	} {
		for _, providerCount := range []int{1, 2} {
			t.Run(fmt.Sprintf("%s/%d_providers", locale.language, providerCount), func(t *testing.T) {
				registry := jsplugin.NewRegistry()
				keys := []string{"private-provider-alpha", "private-provider-beta"}[:providerCount]
				for index, key := range keys {
					_, err := registry.Register(distributorEndpointPluginSource(key, constant.ChannelTypeKling+index), jsplugin.Options{})
					require.NoError(t, err)
				}
				generation := registry.Generation()
				candidates := generation.LookupEndpointCandidates("POST", "/v1/responses", "task-model")
				require.Len(t, candidates, providerCount)

				var logs bytes.Buffer
				common.LogWriterMu.Lock()
				previousWriter := gin.DefaultErrorWriter
				gin.DefaultErrorWriter = &logs
				common.LogWriterMu.Unlock()
				t.Cleanup(func() {
					common.LogWriterMu.Lock()
					gin.DefaultErrorWriter = previousWriter
					common.LogWriterMu.Unlock()
				})

				router := gin.New()
				router.POST("/v1/responses", RequestId(), func(c *gin.Context) {
					common.SetContextKey(c, constant.ContextKeyUsingGroup, group)
					c.Set("resolved_task_model", "task-model")
					c.Set("expected_task_plugin_key", keys[0])
					c.Set(jsplugin.ContextKeyPinnedPlugin, jsplugin.PinnedPlugin{Generation: generation, Plugin: candidates[0].Plugin})
					if providerCount > 1 {
						c.Set(jsplugin.ContextKeyPinnedEndpoint, jsplugin.PinnedEndpoint{
							Generation: generation, Plugin: candidates[0].Plugin,
							Protocol: candidates[0].Protocol, Operation: candidates[0].Operation,
							Model: "task-model", Candidates: candidates,
						})
					}
				}, Distribute(), func(c *gin.Context) {
					t.Error("unavailable requests must stop before the relay handler")
					c.Status(http.StatusNoContent)
				})
				request := httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
				request.Header.Set("Accept-Language", locale.language)
				recorder := httptest.NewRecorder()
				router.ServeHTTP(recorder, request)

				require.Equal(t, http.StatusServiceUnavailable, recorder.Code)
				requestID := recorder.Header().Get(common.RequestIdKey)
				require.NotEmpty(t, requestID)
				assert.JSONEq(t, fmt.Sprintf(`{"error":{"message":%q,"type":"new_api_error","code":"model_not_found"}}`,
					locale.message+" (request id: "+requestID+")"), recorder.Body.String())
				assert.NotContains(t, recorder.Body.String(), "disable or override")
				for _, key := range keys {
					assert.NotContains(t, recorder.Body.String(), key)
					assert.Contains(t, logs.String(), key)
				}
				assert.Contains(t, logs.String(), requestID)
				assert.Contains(t, logs.String(), `group="`+group+`"`)
				assert.Contains(t, logs.String(), `model="task-model"`)
				assert.Contains(t, logs.String(), "reason=no_eligible_channel")
			})
		}
	}
}

func TestNoAvailableChannelMessageWithoutPlugin(t *testing.T) {
	require.NoError(t, i18n.Init())
	plain, _ := gin.CreateTestContext(nil)
	plain.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	plain.Request.Header.Set("Accept-Language", "en")
	generic := noAvailableChannelMessage(plain, "default", "gpt-4o")
	assert.NotContains(t, generic, "task plugin")
	assert.Contains(t, generic, "gpt-4o")
}

func TestSharedEndpointRebindsToSelectedType61Plugin(t *testing.T) {
	registry := jsplugin.NewRegistry()
	for _, key := range []string{"alpha", "beta"} {
		source := strings.Replace(distributorEndpointPluginSource(key, 0), "channelTypes: [0],", "", 1)
		_, err := registry.Register(source, jsplugin.Options{})
		require.NoError(t, err)
	}
	generation := registry.Generation()
	candidates := generation.LookupEndpointCandidates("POST", "/v1/responses", "task-model")
	require.Len(t, candidates, 2)
	c, _ := gin.CreateTestContext(nil)
	c.Set(jsplugin.ContextKeyPinnedPlugin, jsplugin.PinnedPlugin{Generation: generation, Plugin: candidates[0].Plugin})
	c.Set(jsplugin.ContextKeyPinnedEndpoint, jsplugin.PinnedEndpoint{Generation: generation, Plugin: candidates[0].Plugin, Protocol: candidates[0].Protocol, Operation: candidates[0].Operation, Model: "task-model", Candidates: candidates})
	c.Set("expected_task_plugin_key", "alpha")
	channel := &model.Channel{Id: 2, Type: constant.ChannelTypeTaskPlugin}
	channel.SetSetting(dto.ChannelSettings{TaskPluginKey: "unrelated"})
	assert.False(t, channelMatchesExpectedTaskPlugin(c, channel, "alpha"))
	channel.SetSetting(dto.ChannelSettings{TaskPluginKey: "beta"})
	require.Nil(t, SetupContextForSelectedChannel(c, channel, "task-model"))
	assert.Equal(t, "beta", c.GetString("task_plugin_key"))
	assert.Equal(t, "beta", c.GetString("expected_task_plugin_key"))
	assert.Equal(t, "beta", c.MustGet(jsplugin.ContextKeyPinnedEndpoint).(jsplugin.PinnedEndpoint).Plugin.Meta.Key)
}

// On a native path two plugins declare, the selected channel names the
// executing plugin, which takes over the route and the task identity.
func TestSharedNativeRouteRebindsToSelectedPlugin(t *testing.T) {
	registry := jsplugin.NewRegistry()
	for _, key := range []string{"route-alpha", "route-beta"} {
		_, err := registry.Register(fmt.Sprintf(`
export const meta = {apiVersion: 1, key: %q, name: %q, version: "1.0.0", author: {name: "Test"}, models: ["task-model"], fetchMode: "per_task",
	routes: [{method: "POST", path: "/probe/v1/jobs", type: "submit", decode: "decode", render: "render"}]};
export const native = {decode() { return {}; }, render() { return {}; }};
export function buildSubmitRequest() { return {}; }
export function parseSubmitResponse() { return {}; }
export function buildQueryRequest() { return {}; }
export function parseTaskResult() { return {}; }
`, key, key), jsplugin.Options{})
		require.NoError(t, err)
	}
	generation := registry.Generation()
	candidates := generation.LookupDeclaredRoutes("POST", "/probe/v1/jobs")
	require.Len(t, candidates, 2)
	c, _ := gin.CreateTestContext(nil)
	c.Set(jsplugin.ContextKeyPinnedPlugin, jsplugin.PinnedPlugin{Generation: generation, Plugin: candidates[0].Plugin})
	c.Set(jsplugin.ContextKeyPinnedRoute, jsplugin.PinnedRoute{Generation: generation, Plugin: candidates[0].Plugin, Route: candidates[0].Route, Candidates: candidates})
	c.Set("expected_task_plugin_key", "route-alpha")
	channel := &model.Channel{Id: 3, Type: constant.ChannelTypeTaskPlugin}
	channel.SetSetting(dto.ChannelSettings{TaskPluginKey: "unrelated"})
	assert.False(t, channelMatchesExpectedTaskPlugin(c, channel, "route-alpha"))
	channel.SetSetting(dto.ChannelSettings{TaskPluginKey: "route-beta"})

	require.Nil(t, SetupContextForSelectedChannel(c, channel, "task-model"))
	pinned := c.MustGet(jsplugin.ContextKeyPinnedRoute).(jsplugin.PinnedRoute)
	assert.Same(t, candidates[1].Plugin, pinned.Plugin)
	assert.Equal(t, candidates[1].Route, pinned.Route)
	assert.Same(t, candidates[1].Plugin, c.MustGet(jsplugin.ContextKeyPinnedPlugin).(jsplugin.PinnedPlugin).Plugin)
	for _, key := range []string{"expected_task_plugin_key", "task_plugin_key", "platform"} {
		assert.Equal(t, "route-beta", c.GetString(key), key)
	}
}

func TestChannelMatchesExpectedTaskPluginUsesNewAPIExtensions(t *testing.T) {
	channel := &model.Channel{Type: constant.ChannelTypeNewAPI}
	channel.SetSetting(dto.ChannelSettings{TaskPluginKey: "single", TaskExtendPluginKeys: []string{"ext-alpha", "ext-beta"}})

	assert.True(t, channelMatchesExpectedTaskPlugin(nil, channel, "ext-alpha"))
	assert.True(t, channelMatchesExpectedTaskPlugin(nil, channel, "single"), "the single key stays valid on a New API channel")
	assert.False(t, channelMatchesExpectedTaskPlugin(nil, channel, "ext-gamma"))
	assert.True(t, channelMatchesExpectedTaskPlugin(nil, channel, ""), "requests without a pinned plugin still use the gateway")
	assert.False(t, channelMatchesExpectedTaskPlugin(nil, &model.Channel{Type: constant.ChannelTypeNewAPI}, "ext-alpha"))
}

func TestSharedEndpointRebindsToBoundNewAPIExtension(t *testing.T) {
	registry := jsplugin.NewRegistry()
	for _, key := range []string{"alpha", "beta"} {
		source := strings.Replace(distributorEndpointPluginSource(key, 0), "channelTypes: [0],", "", 1)
		_, err := registry.Register(source, jsplugin.Options{})
		require.NoError(t, err)
	}
	generation := registry.Generation()
	candidates := generation.LookupEndpointCandidates("POST", "/v1/responses", "task-model")
	require.Len(t, candidates, 2)
	pin := func(expected string) *gin.Context {
		pinned := candidates[0]
		if candidates[1].Plugin.Meta.Key == expected {
			pinned = candidates[1]
		}
		c, _ := gin.CreateTestContext(nil)
		c.Set(jsplugin.ContextKeyPinnedPlugin, jsplugin.PinnedPlugin{Generation: generation, Plugin: pinned.Plugin})
		c.Set(jsplugin.ContextKeyPinnedEndpoint, jsplugin.PinnedEndpoint{Generation: generation, Plugin: pinned.Plugin, Protocol: pinned.Protocol, Operation: pinned.Operation, Model: "task-model", Candidates: candidates})
		c.Set("expected_task_plugin_key", expected)
		return c
	}

	channel := &model.Channel{Id: 3, Type: constant.ChannelTypeNewAPI}
	channel.SetSetting(dto.ChannelSettings{TaskExtendPluginKeys: []string{"unrelated"}})
	assert.False(t, channelMatchesExpectedTaskPlugin(pin("alpha"), channel, "alpha"))

	channel.SetSetting(dto.ChannelSettings{TaskExtendPluginKeys: []string{"beta"}})
	c := pin("alpha")
	require.Nil(t, SetupContextForSelectedChannel(c, channel, "task-model"))
	assert.Equal(t, "beta", c.GetString("task_plugin_key"), "the only bound candidate executes")
	assert.Equal(t, "beta", c.GetString("expected_task_plugin_key"))
	assert.Equal(t, "beta", c.MustGet(jsplugin.ContextKeyPinnedEndpoint).(jsplugin.PinnedEndpoint).Plugin.Meta.Key)

	channel.SetSetting(dto.ChannelSettings{TaskExtendPluginKeys: []string{"alpha", "beta"}})
	c = pin("beta")
	require.Nil(t, SetupContextForSelectedChannel(c, channel, "task-model"))
	assert.Equal(t, "alpha", c.GetString("task_plugin_key"), "the first bound candidate executes regardless of the earlier pin")
	assert.Equal(t, "alpha", c.MustGet(jsplugin.ContextKeyPinnedEndpoint).(jsplugin.PinnedEndpoint).Plugin.Meta.Key)
}

func setupModelWeeklyShareDistributionTest(t *testing.T) {
	t.Helper()
	require.NoError(t, i18n.Init())
	previousDB, previousLogDB := model.DB, model.LOG_DB
	previousMain, previousLog := common.MainDatabaseType(), common.LogDatabaseType()
	previousRedis := common.RedisEnabled
	previousMemory := common.MemoryCacheEnabled
	previousRetryTimes := common.RetryTimes
	previousLogConsume := common.LogConsumeEnabled
	previousEnabled := setting.GetModelWeeklyShareEnabled()
	previousWarn := setting.GetModelWeeklyShareWarnPercent()
	database, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := database.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	require.NoError(t, database.AutoMigrate(&model.Log{}, &model.UserSubscription{}, &model.Model{}, &model.User{}, &model.Channel{}, &model.Ability{}))
	model.DB, model.LOG_DB = database, database
	common.SetDatabaseTypes(common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	common.RedisEnabled = false
	common.MemoryCacheEnabled = true
	common.RetryTimes = 0
	common.LogConsumeEnabled = true
	require.NoError(t, setting.UpdateModelWeeklyShareWarnPercent("80"))
	service.ResetModelWeeklyShareCaches()
	t.Cleanup(func() {
		service.ResetModelWeeklyShareCaches()
		model.DB, model.LOG_DB = previousDB, previousLogDB
		if model.DB != nil && common.MemoryCacheEnabled {
			model.InitChannelCache()
		}
		common.SetDatabaseTypes(previousMain, previousLog)
		common.RedisEnabled = previousRedis
		common.MemoryCacheEnabled = previousMemory
		common.RetryTimes = previousRetryTimes
		common.LogConsumeEnabled = previousLogConsume
		setting.SetModelWeeklyShareEnabled(previousEnabled)
		require.NoError(t, setting.UpdateModelWeeklyShareWarnPercent(strconv.Itoa(previousWarn)))
		require.NoError(t, sqlDB.Close())
	})
	channel := model.Channel{Name: "weekly-share-channel", Type: constant.ChannelTypeOpenAI, Key: "sk-test", Status: common.ChannelStatusEnabled, Group: "default", Models: "share-model,other-model,mj_imagine,swap_face,mj_upscale,mj_video,mj_upload"}
	require.NoError(t, database.Create(&channel).Error)
	for _, modelName := range []string{"share-model", "other-model", "mj_imagine", "swap_face", "mj_upscale", "mj_video", "mj_upload"} {
		require.NoError(t, database.Create(&model.Ability{Group: "default", Model: modelName, ChannelId: channel.Id, Enabled: true, Weight: 1}).Error)
	}
	require.NoError(t, database.Create(&model.Model{ModelName: "share-model", WeeklySharePercent: 60, Status: 1}).Error)
	now := common.GetTimestamp()
	require.NoError(t, database.Create(&model.UserSubscription{UserId: 1, AmountTotal: 100000, Status: "active", EndTime: now + 3600}).Error)
	model.InitChannelCache()
}

func runModelWeeklyShareRequest(t *testing.T, body string) (*httptest.ResponseRecorder, *int) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	downstream := 0
	router := gin.New()
	router.POST("/v1/chat/completions", func(c *gin.Context) {
		c.Set("id", 1)
		c.Set("username", "weekly-share-user")
		common.SetContextKey(c, constant.ContextKeyUsingGroup, "default")
	}, Distribute(), func(c *gin.Context) {
		downstream++
		c.Status(http.StatusOK)
	})
	request := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept-Language", "zh-CN")
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, request)
	return recorder, &downstream
}

func TestDistributeModelWeeklyShare(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct {
		name            string
		enabled         bool
		spent           int64
		body            string
		repeat          int
		wantStatus      int
		wantCode        string
		wantMessagePart string
		wantDownstream  int
	}{
		{name: "over cap blocks", enabled: true, spent: 60001, body: `{"model":"share-model","messages":[]}`, wantStatus: http.StatusForbidden, wantCode: "model_weekly_share_exceeded", wantMessagePart: "60%", wantDownstream: 0},
		{name: "background request does not consume warning then main loop warns", enabled: true, spent: 48000, body: `{"model":"share-model","messages":[]}`, repeat: 1, wantStatus: http.StatusOK, wantDownstream: 1},
		{name: "empty tools does not consume warning", enabled: true, spent: 48000, body: `{"model":"share-model","tools":[],"messages":[]}`, wantStatus: http.StatusOK, wantDownstream: 1},
		{name: "main loop at warn line warns once", enabled: true, spent: 48000, body: `{"model":"share-model","tools":[{"type":"function","function":{"name":"t"}}],"messages":[]}`, wantStatus: http.StatusForbidden, wantCode: "model_weekly_share_warning", wantMessagePart: "请先压缩上下文", wantDownstream: 0},
		{name: "unconfigured model allowed", enabled: true, spent: 60001, body: `{"model":"other-model","messages":[]}`, wantStatus: http.StatusOK, wantDownstream: 1},
		{name: "disabled allows", enabled: false, spent: 60001, body: `{"model":"share-model","messages":[]}`, wantStatus: http.StatusOK, wantDownstream: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setupModelWeeklyShareDistributionTest(t)
			now := common.GetTimestamp()
			require.NoError(t, model.DB.Create(&model.Log{UserId: 1, Type: model.LogTypeConsume, ModelName: "share-model", Quota: int(tc.spent), CreatedAt: now}).Error)
			setting.SetModelWeeklyShareEnabled(tc.enabled)
			service.ResetModelWeeklyShareCaches()
			for i := 0; i < max(tc.repeat, 1); i++ {
				recorder, downstream := runModelWeeklyShareRequest(t, tc.body)
				assert.Equal(t, tc.wantStatus, recorder.Code)
				assert.Equal(t, tc.wantDownstream, *downstream)
				if tc.wantCode != "" {
					var body struct {
						Error struct {
							Code    string `json:"code"`
							Message string `json:"message"`
						} `json:"error"`
					}
					require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &body))
					assert.Equal(t, tc.wantCode, body.Error.Code)
					assert.Contains(t, body.Error.Message, tc.wantMessagePart)
				}
			}
		})
	}

	t.Run("modifier suffix resolves to the same model record", func(t *testing.T) {
		setupModelWeeklyShareDistributionTest(t)
		require.NoError(t, model.DB.Create(&model.Log{UserId: 1, Type: model.LogTypeConsume, ModelName: "share-model", Quota: 60001, CreatedAt: common.GetTimestamp()}).Error)
		setting.SetModelWeeklyShareEnabled(true)
		service.ResetModelWeeklyShareCaches()
		recorder, downstream := runModelWeeklyShareRequest(t, `{"model":"share-model@thinking:on","messages":[]}`)
		assert.Equal(t, http.StatusForbidden, recorder.Code)
		assert.Equal(t, 0, *downstream)
	})
}

func TestDistributeModelWeeklyShareWarningOnceAndConsumedByMainLoop(t *testing.T) {
	setupModelWeeklyShareDistributionTest(t)
	require.NoError(t, model.DB.Create(&model.Log{UserId: 1, Type: model.LogTypeConsume, ModelName: "share-model", Quota: 48000, CreatedAt: common.GetTimestamp()}).Error)
	setting.SetModelWeeklyShareEnabled(true)
	service.ResetModelWeeklyShareCaches()

	backgroundBody := `{"model":"share-model","messages":[]}`
	recorder, downstream := runModelWeeklyShareRequest(t, backgroundBody)
	assert.Equal(t, http.StatusOK, recorder.Code)
	assert.Equal(t, 1, *downstream)
	recorder, downstream = runModelWeeklyShareRequest(t, `{"model":"share-model","tools":[],"messages":[]}`)
	assert.Equal(t, http.StatusOK, recorder.Code)
	assert.Equal(t, 1, *downstream)

	mainLoopBody := `{"model":"share-model","tools":[{"type":"function","function":{"name":"t"}}],"messages":[]}`
	recorder, downstream = runModelWeeklyShareRequest(t, mainLoopBody)
	assert.Equal(t, http.StatusForbidden, recorder.Code)
	assert.Equal(t, 0, *downstream)
	assert.Contains(t, recorder.Body.String(), "model_weekly_share_warning")

	recorder, downstream = runModelWeeklyShareRequest(t, mainLoopBody)
	assert.Equal(t, http.StatusOK, recorder.Code)
	assert.Equal(t, 1, *downstream)
}

func TestDistributeModelWeeklyShareExemptsTaskSubmission(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct {
		name string
		path string
		set  func(c *gin.Context)
	}{
		{name: "openai videos submit", path: "/v1/videos", set: func(c *gin.Context) {}},
		{name: "video generations submit", path: "/v1/video/generations", set: func(c *gin.Context) { c.Set("resolved_task_model", "share-model") }},
		{name: "legacy task submit", path: "/v1/tasks/plugin", set: func(c *gin.Context) { c.Set("resolved_task_model", "share-model") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setupModelWeeklyShareDistributionTest(t)
			require.NoError(t, model.DB.Create(&model.Log{UserId: 1, Type: model.LogTypeConsume, ModelName: "share-model", Quota: 60001, CreatedAt: common.GetTimestamp()}).Error)
			setting.SetModelWeeklyShareEnabled(true)
			service.ResetModelWeeklyShareCaches()
			downstream := 0
			router := gin.New()
			router.POST(tc.path, func(c *gin.Context) {
				c.Set("id", 1)
				c.Set("username", "weekly-share-user")
				common.SetContextKey(c, constant.ContextKeyUsingGroup, "default")
				tc.set(c)
			}, Distribute(), func(c *gin.Context) { downstream++; c.Status(http.StatusOK) })
			request := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(`{"model":"share-model","prompt":"x"}`))
			request.Header.Set("Content-Type", "application/json")
			recorder := httptest.NewRecorder()
			router.ServeHTTP(recorder, request)
			assert.Equal(t, http.StatusOK, recorder.Code)
			assert.Equal(t, 1, downstream)
		})
	}
	// Sanity: a normal relay in the same over-cap state is still blocked.
	setupModelWeeklyShareDistributionTest(t)
	require.NoError(t, model.DB.Create(&model.Log{UserId: 1, Type: model.LogTypeConsume, ModelName: "share-model", Quota: 60001, CreatedAt: common.GetTimestamp()}).Error)
	setting.SetModelWeeklyShareEnabled(true)
	service.ResetModelWeeklyShareCaches()
	recorder, downstream := runModelWeeklyShareRequest(t, `{"model":"share-model","messages":[]}`)
	assert.Equal(t, http.StatusForbidden, recorder.Code)
	assert.Equal(t, 0, *downstream)
}

func TestDistributeModelWeeklyShareExemptsMidjourneySubmission(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct {
		name  string
		path  string
		body  string
		model string
	}{
		{name: "imagine", path: "/mj/submit/imagine", body: `{"prompt":"a cat"}`, model: "mj_imagine"},
		{name: "mode prefixed imagine", path: "/fast/mj/submit/imagine", body: `{"prompt":"a cat"}`, model: "mj_imagine"},
		{name: "swap face", path: "/mj/insight-face/swap", body: `{}`, model: "swap_face"},
		{name: "action", path: "/mj/submit/action", body: `{"customId":"MJ::JOB::upsample::1::abc"}`, model: "mj_upscale"},
		{name: "video", path: "/mj/submit/video", body: `{}`, model: "mj_video"},
		{name: "upload discord images", path: "/mj/submit/upload-discord-images", body: `{}`, model: "mj_upload"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setupModelWeeklyShareDistributionTest(t)
			require.NoError(t, model.DB.Create(&model.Model{ModelName: "mj_", NameRule: model.NameRulePrefix, WeeklySharePercent: 60, Status: 1}).Error)
			require.NoError(t, model.DB.Create(&model.Model{ModelName: "swap_face", WeeklySharePercent: 60, Status: 1}).Error)
			require.NoError(t, model.DB.Create(&model.Log{UserId: 1, Type: model.LogTypeConsume, ModelName: tc.model, Quota: 60001, CreatedAt: common.GetTimestamp()}).Error)
			setting.SetModelWeeklyShareEnabled(true)
			service.ResetModelWeeklyShareCaches()
			downstream := 0
			router := gin.New()
			router.POST(tc.path, func(c *gin.Context) {
				c.Set("id", 1)
				c.Set("username", "weekly-share-user")
				common.SetContextKey(c, constant.ContextKeyUsingGroup, "default")
			}, Distribute(), func(c *gin.Context) { downstream++; c.Status(http.StatusOK) })
			request := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(tc.body))
			request.Header.Set("Content-Type", "application/json")
			recorder := httptest.NewRecorder()
			router.ServeHTTP(recorder, request)
			assert.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
			assert.Equal(t, 1, downstream)
		})
	}
	t.Run("midjourney usage still counts for normal requests", func(t *testing.T) {
		setupModelWeeklyShareDistributionTest(t)
		require.NoError(t, model.DB.Create(&model.Model{ModelName: "mj_", NameRule: model.NameRulePrefix, WeeklySharePercent: 60, Status: 1}).Error)
		require.NoError(t, model.DB.Create(&model.Log{UserId: 1, Type: model.LogTypeConsume, ModelName: "mj_imagine", Quota: 60001, CreatedAt: common.GetTimestamp()}).Error)
		setting.SetModelWeeklyShareEnabled(true)
		service.ResetModelWeeklyShareCaches()
		downstream := 0
		router := gin.New()
		router.POST("/mj/submit/imagine", func(c *gin.Context) {
			c.Set("id", 1)
			c.Set("username", "weekly-share-user")
			common.SetContextKey(c, constant.ContextKeyUsingGroup, "default")
		}, Distribute(), func(c *gin.Context) { downstream++; c.Status(http.StatusOK) })
		request := httptest.NewRequest(http.MethodPost, "/mj/submit/imagine", strings.NewReader(`{"prompt":"a cat"}`))
		request.Header.Set("Content-Type", "application/json")
		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, request)
		assert.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
		assert.Equal(t, 1, downstream)

		recorder, chatDownstream := runModelWeeklyShareRequest(t, `{"model":"mj_imagine","messages":[]}`)
		assert.Equal(t, http.StatusForbidden, recorder.Code)
		assert.Equal(t, 0, *chatDownstream)
		assert.Contains(t, recorder.Body.String(), "model_weekly_share_exceeded")
	})
}

func TestDistributeModelWeeklySharePinnedChannelAndPrefixRule(t *testing.T) {
	gin.SetMode(gin.TestMode)
	t.Run("pinned channel is still checked", func(t *testing.T) {
		setupModelWeeklyShareDistributionTest(t)
		require.NoError(t, model.DB.Create(&model.Log{UserId: 1, Type: model.LogTypeConsume, ModelName: "share-model", Quota: 60001, CreatedAt: common.GetTimestamp()}).Error)
		setting.SetModelWeeklyShareEnabled(true)
		service.ResetModelWeeklyShareCaches()
		var channel model.Channel
		require.NoError(t, model.DB.Where("name = ?", "weekly-share-channel").First(&channel).Error)
		downstream := 0
		router := gin.New()
		router.POST("/v1/chat/completions", func(c *gin.Context) {
			c.Set("id", 1)
			c.Set("username", "weekly-share-user")
			common.SetContextKey(c, constant.ContextKeyUsingGroup, "default")
			service.GetChannelConstraints(c).AddPin(taskdto.ChannelPin{ChannelId: channel.Id, Source: taskdto.PinSourceToken, Rank: taskdto.PinRankToken, RetryMode: taskdto.PinRetrySingleAttempt})
		}, Distribute(), func(c *gin.Context) { downstream++; c.Status(http.StatusOK) })
		request := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"share-model","messages":[]}`))
		request.Header.Set("Content-Type", "application/json")
		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, request)
		assert.Equal(t, http.StatusForbidden, recorder.Code)
		assert.Equal(t, 0, downstream)
	})
	t.Run("prefix metadata rule applies the percent", func(t *testing.T) {
		setupModelWeeklyShareDistributionTest(t)
		require.NoError(t, model.DB.Where("model_name = ?", "share-model").Delete(&model.Model{}).Error)
		require.NoError(t, model.DB.Create(&model.Model{ModelName: "share-", NameRule: model.NameRulePrefix, WeeklySharePercent: 60, Status: 1}).Error)
		require.NoError(t, model.DB.Create(&model.Log{UserId: 1, Type: model.LogTypeConsume, ModelName: "share-model", Quota: 60001, CreatedAt: common.GetTimestamp()}).Error)
		setting.SetModelWeeklyShareEnabled(true)
		service.ResetModelWeeklyShareCaches()
		recorder, downstream := runModelWeeklyShareRequest(t, `{"model":"share-model","messages":[]}`)
		assert.Equal(t, http.StatusForbidden, recorder.Code)
		assert.Equal(t, 0, *downstream)
	})
}
