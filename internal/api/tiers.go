package api

import (
	"net/http"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/lukaskoebe/sandbox-studio/internal/mcp"
	"github.com/lukaskoebe/sandbox-studio/internal/remote"
)

// Tiers: what a paired device may do (docs/design/remote-access.md#what-a-remote-device-may-do).
// Every operation is named here; one that isn't is local only, so a new operation fails
// closed until it is sorted. TestEveryOperationHasATier keeps the lists complete. A device may
// do step-up operations after a passkey check in the last 10 minutes (remote.Tiers).
//
// Read is everything the UI shows except secret values. Steer is chats, answers, comments,
// approvals of network requests and browser clicks, starting and stopping computers,
// terminals, tasks and Lead plans. Step-up is pushes and pull requests, rules, security levels,
// providers, teammates, MCP servers and sign-ins, deleting computers and environments, restore,
// export and import, updates, and writing secrets. Local only is what opens the host or the LAN,
// reads the host's own secrets, or controls the Studio process.
var tierLists = map[remote.Tier][]string{
	remote.Read: {
		// environments, computers and their files
		"getHealth", "getSummary", "listEnvironments", "listSandboxes", "getSandbox", "getSandboxDisks", "getSandboxUsage", "getSandboxLineage", "getLineageTree",
		"getSandboxImport", "getSandboxTools", "getClaudeSignIn", "getStudioModel", "getSandboxMCP", "listDisksToMove", "getNestedVirt", "listPorts", "listFiles", "readFile", "downloadFile",
		"indexFiles", "fileSpace", "gitStatus", "gitDiff", "gitBlob", "getTurnChanges", "getPushCommit", "getPushBlob", "getPushPullRequest", "getReviewHead", "listCheckpoints",
		"getCheckpointSchedule", "listSessions", "sessionLines", "listTerminals", "listTerminalPictures", "listEnvironmentTerminals", "getHarnessRelease", "listMerges", "getMerge",
		// templates and builds
		"listTemplates", "getTemplate", "getTemplateSpecVocabulary", "listBuildJobs", "getBuildJob", "getBuildJobLog", "listTemplateSources",
		// approvals, network and recordings
		"listApprovals", "listEnvironmentApprovals", "getApproval", "getReviewer", "listRules", "listGrants", "listConnections", "getRecording", "listRecordedRequests",
		"listPrivateHosts", "listHostPorts",
		// chats, teammates, tasks and Lead
		"listChats", "listSandboxChats", "getChat", "listTeammates", "getTeammate", "teammateTimeline",
		"getTeammateRepository", "readTeammateRepositoryFile", "getEnvironmentSettingsRepository", "getRepositoryCopy", "getEnvironmentRepository",
		"readEnvironmentRepositoryFile", "getEnvironmentRepositoryLog", "planEnvironmentRepositoryFile", "getTeammateRepositoryLog", "downloadTeammateRepositoryFile", "getTeammateMemoryStorage", "getTeammateSettingsApplied",
		"listTeammateArtifacts", "getTeammateArtifact", "downloadTeammateArtifact", "downloadTeammateActivity", "listHeartbeats", "listTeammateTasks",
		"listTeammateTaskRuns", "listTaskRuns", "listRoutines", "getTeammateTurns", "getTeammateFallback", "getLead", "getLeadDay", "getLeadPlan", "listLeadAsks", "listLeadOrders", "listLeadPlans",
		// memory
		"getMemoryIndex", "getMemoryPage", "listMemoryPages", "listMemoryFacts", "getMemoryFact", "listMemoryScopes", "searchMemory", "listMemorySessions",
		"getMemorySessionLog", "listMemorySuggestions", "listMemoryConflicts", "getMemoryConflict", "listMemoryDreams", "getMemoryQuality",
		"getMemoryUsage", "lintMemory", "listMemoryRemovals",
		// providers, secrets (names only), MCP servers and forges
		"listProviders", "listProviderKinds", "listModelPrices", "listSecrets", "listSecretKinds", "listMCPServers", "getMCPServer", "getMCPServerLog", "listMCPTools",
		"listMCPCalls", "listMCPRules", "listMCPToolViews", "listMCPWatches", "listReminders", "getChatBackground", "getChatTaskOutput", "listJobs", "getJobLog", "listApps", "getApp", "listMCPTemplates", "searchMCPRegistry", "lookupMCPLink", "searchMCPPackages",
		"listForges", "listForgeRepositories", "getGitRules",
		// the browser
		"getBrowser", "getBrowserCursor", "getBrowserCursors", "getBrowserElement", "listBrowserActions", "listBrowserDownloads", "listBrowserPatterns",
		// settings and system, as shown
		"getDoctor", "getHostDisk", "getImageUsage", "getAutostart", "getSSHAccess", "getSSHAgent", "getGitSigning", "getHostGitIdentity", "getTrackers", "getUpdates", "getHarnessUpdates", "getCurated",
		"getOnboarding", "getSetup", "getChatStepsSetting", "getTerminalSetting", "getWritingSetting", "getPreviewSetting", "getNotifyElsewhere",
		// remote access
		"getRemoteAccess", "getRemoteUnticked", "listRemoteDevices", "listRemoteLog",
	},
	remote.Steer: {
		// chats
		"createChat", "sendPrompt", "queuePrompt", "unqueuePrompt", "steerQueuedPrompt", "cancelChat", "answerQuestion", "setChatModel", "setChatEffort", "returnToChat",
		"openChatInTerminal", "renameChat", "undoTurn", "deleteChat",
		// approvals and reviews: decideApproval refuses a device what isn't steering (deviceMayDecide)
		"decideApproval", "allowEditedMCPCall", "sendReviewFeedback",
		// MCP watches agents started
		"stopMCPWatch",
		// reminders agents set
		"cancelReminder", "endTeammateFallback",
		// a teammate that goes on by itself: off needs no passkey check, on does
		"stopTeammateOnItsOwn",
		// a local MCP server's VM, as a computer's
		"stopMCPBroker",
		// jobs and a chat's background work
		"stopJob", "restartJob", "endChatBackground",
		// the apps teammates keep: opening one may start its computer
		"openApp", "stopApp", "restartApp", "openAppOnDevice", "openPreviewOnDevice",
		// Lead
		"askLead", "leadSeen", "summarizeLeadDay", "createLeadOrder", "setLeadOrder", "deleteLeadOrder", "runLeadOrder", "createLeadPlan",
		"messageLeadPlan", "cancelLeadPlan",
		// memory edits
		"createMemoryPage", "updateMemoryPage", "deleteMemoryPage", "createMemoryFact", "updateMemoryFact", "deleteMemoryFact", "promoteMemoryFact",
		"editTeammateRepositoryFile",
		"retractMemoryFact", "answerMemoryRemovals", "acceptMemorySuggestion", "dismissMemorySuggestion", "resolveMemoryConflict", "appendMemoryTimeline", "startMemoryDream",
		// merges between computers
		"checkMerge", "startMerge", "acceptMerge", "abortMerge",
		// computers
		"createSandbox", "createTemplateSandbox", "startSandbox", "stopSandbox", "suspendSandbox", "resumeSandbox", "repairSandboxVM", "resizeSandbox",
		"resizeSandboxDisks", "setSandboxBase", "clearSandboxBase", "forkSandbox", "rebaseSandbox", "createCheckpoint", "renameCheckpoint",
		"setCheckpointSchedule", "cloneRepository", "uploadFile", "pasteFile", "updateSandboxHarness", "keepSandboxHarness", "stopPort", "dismissSandboxProgress",
		"startSession", "stopSession", "closeTerminal", "renameTerminal", "cancelSandboxImport",
		// builds
		"validateBuildSource", "cancelBuildJob",
		// teammates' heartbeats and tasks
		"setTeammateHeartbeat", "clearTeammateHeartbeat", "createTeammateTask", "updateTeammateTask", "runTeammateTask",
		// the browser
		"controlBrowser", "goBrowser", "navigateBrowser", "findInBrowser", "setBrowserTakeover", "resizeBrowser", "unkeepBrowserSize", "closeBrowserSession",
		"setBrowserOwnTab", "setBrowserSharePages", "sendBrowserDownload", "pasteBrowserFile", "giveBrowserComputerFiles",
		// forges, without changing them
		"testForge", "dismissForgeAgentHint", "refreshMerge",
		// the copy of the Studio repositories, where the user sent it
		"pushRepositoryCopy",
		// the UI's own state
		"setOnboarding", "setSetup", "setChatStepsSetting", "setTerminalSetting", "setWritingSetting", "setPreviewSetting", "checkUpdates",
		// remote access: a device may revoke devices, itself included. Removing a passkey asks
		// for a passkey check in the handler, unless a device removes its own last one.
		"revokeRemoteDevice", "revokeAllRemoteDevices", "deleteRemotePasskey",
	},
	remote.StepUp: {
		// Claude Code sign-ins in computers
		"signOutClaude", "signOutTeammateComputers",
		// environments, builds and templates
		"createEnvironment", "renameEnvironment", "deleteEnvironment", "submitBuildJob", "rebuildTemplate",
		"setTemplateSource", "deleteTemplateSource", "buildTemplateSource",
		// pushes and pull requests
		"openPullRequest", "pushAgain", "revertApproval",
		// rules and security levels
		"createRule", "updateRule", "deleteRule", "revokeGrant", "editEnvironmentRepositoryFile", "deleteEnvironmentRepositoryFile", "setSecurityLevel", "setUnknown", "setTeammateSecurityLevel",
		// teammates
		"createTeammate", "updateTeammate", "deleteTeammate", "copyTeammate", "createDefaultTeammate", "setTeammateMemory", "setTeammateRepository", "checkTeammateMemoryStorage", "setTeammateMemoryStorage", "setTeammateSettingsStorage", "setLeadSettings",
		"setTeammateTurns", "setTeammateFallback", "setTeammateEffort", "setTeammateAlwaysApproveTasks", "removeApp", "setTeammateOnItsOwn",
		// providers and their sign-ins
		"createProvider", "updateProvider", "deleteProvider", "switchProviderToTerminal", "setStudioModel", "listProviderModels", "getProviderLogin", "startProviderLogin", "cancelProviderLogin",
		"sendProviderLoginCode", "pasteProviderLoginToken",
		// what Studio's own model calls cost, which its daily limits count
		"setModelPrices",
		// MCP servers and their sign-ins
		"createMCPServer", "updateMCPServer", "deleteMCPServer", "parseMCPServer", "testMCPServer", "reinstallMCPServer", "checkMCPVersion", "updateMCPVersion", "setMCPToolPolicy", "resetMCPToolView",
		"tryMCPTool", "setMCPAssignments", "setMCPLoginClient", "startMCPLogin", "pasteMCPLogin", "replayMCPLogin", "signOutMCPServer",
		"openMCPLoginWindow", "getMCPLoginWindow", "closeMCPLoginWindow", "restartMCPCompanion", "getMCPCompanionLog",
		"setMCPToolNote", "restartMCPServer", "createMCPRule", "updateMCPRule", "deleteMCPRule",
		// notifications elsewhere: Studio's own calls of an MCP server's tool
		"setNotifyElsewhere", "testNotifyElsewhere",
		// forges
		"createForge", "deleteForge", "parseForgeURL", "scanForgeHostKey", "pinForgeHostKey", "replaceForgeToken", "setForgeAuth", "setForgeAPI",
		"removeForgeAPI",
		// what agents may do on them without asking
		"setGitRule", "clearGitRules",
		// secrets: written, never read
		"createSecret", "updateSecret", "deleteSecret",
		// computers: delete, restore, export and import, recordings, preview sign-ins
		"deleteSandbox", "setSandboxTeammate", "deleteCheckpoint", "restoreCheckpoint", "exportSandbox", "importSandbox", "exportEnvironment",
		"importEnvironment", "exportMemory", "importMemory", "moveSandboxDisks", "setRecording", "clearRecording", "signInPreview", "signOutPreview",
		// the browser's sign-ins and patterns
		"deleteBrowser", "setBrowserStealth", "setBrowserWebGPU", "setBrowserOwnLocalhost", "createBrowserPattern", "deleteBrowserPattern",
		// updates and trackers
		"installUpdate", "setUpdates", "setHarnessUpdates", "cleanImages", "setTrackers",
		// the curated list: an entry turned on again lets more through
		"setCurated",
	},
	remote.Local: {
		// secret values and the host's own logins and files
		"getSecretValue", "listHostFolders", "getHostLogins", "getHostCodexAccount", "listHostOpencodeKeys", "importOpencodeKey",
		// what opens the host and the LAN to computers, and commit signing
		"setHostPorts", "setPrivateHosts", "setGitSigning", "setSSHAccess",
		// where a copy of the settings, the memory and the work of every teammate goes
		"setRepositoryCopy", "stopRepositoryCopy", "lookAtRepositoryCopy", "setUpFromRepositoryCopy",
		// the Studios on other computers, reached with this one's SSH keys
		"listStudios", "addStudio", "renameStudio", "removeStudio", "connectStudio", "openStudio",
		"answerStudioRequest",
		// what opens a computer's app to devices
		"setAppDevices",
		// the environment's settings repository: moving them, and the clone's password
		"setEnvironmentSettingsStorage", "getEnvironmentRepositoryRemote", "rotateEnvironmentRepositoryPassword",
		// the Studio process, its log, and its own browser sessions
		"createDiagnosticsReport", "createDiagnosticsArchive", "setAutostart", "restart", "shutdown", "listWebSessions", "signOutEverywhere",
		"signOutWebSession",
		// DevTools and keyed preview hosts
		"openBrowserDevTools", "openPreview",
		// remote access itself
		"updateRemoteAccess", "createRemoteCA", "openRemotePairing", "getRemotePairing", "allowRemotePairing", "denyRemotePairing",
		"cancelRemotePairing", "renameRemoteDevice", "allowRemotePasskey", "setRemoteCertificate", "removeRemoteCertificate", "setRemoteOffline", "setRemotePreviews",
	},
}

// opTiers is tierLists by operation ID.
var opTiers = func() map[string]remote.Tier {
	m := map[string]remote.Tier{}
	for t, ids := range tierLists {
		for _, id := range ids {
			if prev, ok := m[id]; ok && prev != t {
				panic("api: operation " + id + " has two tiers")
			}
			m[id] = t
		}
	}
	return m
}()

// plainTiers are the tiers of the routes registered on the mux without huma, by pattern.
// Studio's other routes, such as the e2e controls, have none: they are local only.
var plainTiers = map[string]remote.Tier{
	"GET /api/events":                                                                  remote.Read,
	"GET " + mcp.CallbackPath:                                                          remote.Local,
	"GET /api/environments/{env}/chats/{chat}/stream":                                  remote.Read,
	"GET /api/environments/{env}/chats/{chat}/items/{item}/image":                      remote.Read,
	"GET /api/environments/{env}/approvals/{id}/pictures/{n}":                          remote.Read,
	"GET /api/environments/{env}/approvals/{id}/files/{n}":                             remote.Steer, // it starts the server's machine
	"GET /api/environments/{env}/sandboxes/{id}/terminals/{name}/attach":               remote.Steer,
	"GET /api/environments/{env}/providers/{id}/login/terminal":                        remote.StepUp,
	"GET /api/environments/{env}/mcp/{id}/login/{attempt}/window/live":                 remote.StepUp,
	"GET /api/environments/{env}/mcp/{id}/companions/{name}/terminal":                  remote.StepUp,
	"GET /api/environments/{env}/teammates/{teammate}/browser/live":                    remote.Steer,
	"GET /api/environments/{env}/teammates/{teammate}/browser/frame":                   remote.Read,
	"GET /api/environments/{env}/teammates/{teammate}/browser/actions/{id}/screenshot": remote.Read,
	// An artifact's files: the token in the path is the grant (artifacts.go), and Studio's own
	// files for artifacts are the same for everyone.
	"GET /a/{token}/{path...}": remote.Read,
	"GET /_studio/{name...}":   remote.Read,
	"GET /api/live":            remote.Read, // the web UI's socket
	"/":                        remote.Read, // the web UI's files
	// The user's clone of an environment's repository: its password is this computer's alone.
	"GET /git/environments/{env}/environment.git/{rest...}":  remote.Local,
	"POST /git/environments/{env}/environment.git/{rest...}": remote.Local,
}

// TierOf returns the tier of an operation; one without a tier is local only.
func TierOf(operationID string) remote.Tier {
	if t, ok := opTiers[operationID]; ok {
		return t
	}
	return remote.Local
}

// tierExtension is the OpenAPI extension that carries an operation's tier.
const tierExtension = "x-studio-tier"

// addTier puts each operation's tier in the OpenAPI document as it is added.
func addTier(_ *huma.OpenAPI, op *huma.Operation) {
	if op.Extensions == nil {
		op.Extensions = map[string]any{}
	}
	op.Extensions[tierExtension] = string(TierOf(op.OperationID))
}

// RouteTiers returns the tier of a request on mux: its operation's, or its plain route's.
// A route with neither is local only.
func RouteTiers(mux *http.ServeMux, oapi *huma.OpenAPI) func(*http.Request) remote.Tier {
	byPattern := map[string]remote.Tier{}
	for path, item := range oapi.Paths {
		for method, op := range operations(item) {
			if op != nil {
				byPattern[method+" "+path] = TierOf(op.OperationID)
			}
		}
	}
	for p, t := range plainTiers {
		byPattern[p] = t
	}
	return func(r *http.Request) remote.Tier {
		_, pattern := mux.Handler(r)
		if pattern == "/" && (r.URL.Path == "/api" || strings.HasPrefix(r.URL.Path, "/api/")) {
			return remote.Local // no API route: the web UI's catch-all isn't a reason to let it through
		}
		if t, ok := byPattern[pattern]; ok {
			return t
		}
		// A HEAD of a GET route matches the GET pattern.
		if rest, ok := strings.CutPrefix(pattern, "HEAD "); ok {
			if t, ok := byPattern["GET "+rest]; ok {
				return t
			}
		}
		return remote.Local
	}
}

// operations lists a path's operations by method.
func operations(item *huma.PathItem) map[string]*huma.Operation {
	return map[string]*huma.Operation{
		http.MethodGet: item.Get, http.MethodPut: item.Put, http.MethodPost: item.Post, http.MethodDelete: item.Delete,
		http.MethodPatch: item.Patch, http.MethodHead: item.Head, http.MethodOptions: item.Options,
	}
}
