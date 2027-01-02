#!/usr/bin/env bash
# Single source of truth for the CI e2e test buckets.
#
# CI runs the Go e2e suite as several independent jobs, each executing one
# bucket via `go test -run "$(buckets.sh regex <name>)"`. Keeping the lists
# here (instead of inline in ci.yaml) lets `buckets.sh verify` prove the
# buckets are pairwise disjoint and exhaustive, so a new test can never be
# silently dropped from CI again.
#
# Usage:
#   buckets.sh buckets        print the bucket names
#   buckets.sh list <name>    print a bucket's test names, one per line
#   buckets.sh regex <name>   print the anchored ^(A|B|...)$ `go test -run` regex
#   buckets.sh verify         fail unless every test in test/e2e/*_test.go is
#                             in exactly one bucket (or explicitly unbucketed)
set -euo pipefail

cd "$(dirname "$0")"

# The regexes are anchored ^(...)$ — prefix matching (e.g. TestGameServer
# vs TestGameServer_Cascading) would silently run tests in more than one
# bucket.
#
# The buckets are cut by LOGIN PRESSURE, not by feature area. The API's
# login rate limiter is per-IP (5/min, burst 10) plus per-username
# (3/min, burst 6), and every test in a job shares one client IP through
# the kubectl port-forward — so admin logins, not CPU, bound an API
# bucket's wall clock. `operator` does zero logins and runs wide; each
# api bucket stays within its own cluster's login budget (~7 admin
# logins ≈ the per-user burst, so retries absorb the overflow instead
# of exhausting it). `ratelimit` deliberately drains the shared limiter,
# so it runs as a separate, LAST `go test` invocation (Go runs
# non-parallel tests first — inside the main bucket it would starve
# everyone else's logins).

# Login tally (operator bucket): TestGameServer_SecurityOverrideAppliesOnRestart
# does zero logins. TestAPI_SecurityOverride_PermissionAndRootRule adds one
# e2e-admin login and one login as its own custom-role user (two logins).
# TestAPI_VersionedAddresses adds one e2e-admin login (five in this bucket).
bucket_operator() { cat <<'EOF'
TestHelmInstall_AllPodsReady
TestAPI_VersionedAddresses
TestHelmInstall_OperatorSecretNamespaceBoundary
TestHelmInstall_AllCRDsPresent
TestHelmInstall_CRDApplyHookRunsOnFreshInstall
TestHelmInstall_APIHealthz
TestHelmInstall_MetricsNotOnPublicPort
TestHelmInstall_PlainHTTPRefused
TestHelmInstall_APIServerEgressPolicy_AllowsPrivateRanges
TestHelmInstall_BringYourOwnMTLSCA
TestHelmInstall_KeepsOldMTLSSecrets
TestHelmInstall_APILogsClean
TestHelmInstall_OperatorLogsClean
TestCRD_Validation_GameServerWithoutTemplate
TestCRD_Validation_BackupScheduleBadCron
TestCRD_Validation_BackupRequiresServerRef
TestCRD_Validation_GameTemplateRequiresImage
TestCRD_Validation_IdleRejectsBadValues
TestCRD_Validation_TunnelServerAddrInvalid
TestCRD_Validation_TunnelProxyNameInvalid
TestCRD_Validation_TunnelServerAddrValid
TestCRD_Validation_LoadBalancerClassNameLength
TestCRD_Validation_GameTemplateDuplicateSRV
TestCRD_Validation_DNSZoneHostedWithoutHostedSettings
TestCRD_Validation_DNSZoneHostedWithoutSOA
TestCRD_Validation_DNSZoneProviderWithoutCredentials
TestGameServer_SharedFixtureKeepsOriginalUID
TestGameServer_OperatorMaterializesChildren
TestGameServer_SuspendScalesToZeroAndBack
TestGameServer_IdleNeverSleepsWithoutAPlayerCount
TestGameServer_A2SPlayerCountDrivesIdle
TestGameServer_HeartbeatReachesRunning
TestGameServer_PVCSurvivesPodDelete
TestGameServer_ShutdownGraceLetsSaveFinishOnEviction
TestGameServer_InstallTimeDefaultApplies
TestGameServer_TemplateDefaultOverridesInstallTime
TestGameServer_ExplicitStorageClassOverridesDefault
TestGameServer_NonexistentStorageClassSurfacesError
TestGameServer_VersionSwitch
TestGameServer_CustomVersion
TestGameServer_TemplateOnRequestRetainsData
TestGameServer_CorrectedImageRecoversFailedOrdinal
TestGameServer_RestoredRolloutRehearsal
TestGameServer_WipeReportsFailureOnPermissionDenied
TestGameServer_CascadingDelete
TestGameServer_SecurityOverrideAppliesOnRestart
TestGameServer_LoadBalancerClassReplacesTheService
TestGameServer_PortPoolAllocation
TestGameServer_PortPoolServingAllocation
TestGameServer_TunnelCredentialRefusalSurfaced
TestGameServer_IngressNetworkPolicyShapeAndCascade
TestGameServer_NetworkCaptureStartStopDownload
TestGameServer_NetworkCaptureEphemeralContainer
TestGameServer_NetworkCaptureRestartCleanup
TestGameServer_NetworkCaptureConcurrencyRejected
TestNetworkCapture_RetentionExpiry
TestGameTemplate_DeletionWithLiveServer
TestModule_FinalizerBlocksWhileTemplateInUse
TestModule_FailsOnUnreachableRegistry
TestModule_VerifyRejectsUnsignedBundle
TestModule_VerifySignedBundleInstalls
TestModule_DigestPinEnforcedAfterInstall
TestModuleSource_RejectsSSRFTarget
TestModuleSourceAndModule
TestModuleSourceUpload
TestModule_ScaffoldAndPackage
TestModule_SteamcmdScaffoldKeepsNonRootSecurity
TestBackup_OperatorMaterializesJob
TestBackup_StoppedCopiesRemainRestorable
TestBackup_MultiVolumeRecoveryRoundTrip
TestBackup_FailsOnMissingPVC
TestBackup_FailsOnBadCredentials
TestBackup_DeleteForgetsSnapshot
TestBackupSchedule_CreatesBackupCR
TestBackupSchedule_SuspendStopsScheduling
TestBackupSchedule_RetentionTrimsPast
TestBackupSchedule_ConcurrencyForbid
TestRestore_RoundTrip
TestRestore_RejectsMissingBackup
TestRestore_FailsOnMissingSnapshot
TestGameServer_UnownedNamesakeSurvives
TestAddressPool_DefaultPoolNoPreference
TestAddressPool_NamedPoolAssignment
TestAddressPool_NonLoadBalancerIgnored
TestAddressPool_NonexistentPoolError
TestAddressPool_ChangePoolOnRunningServer
TestAddressPool_RESTAPICarriesPool
TestAddressPool_StatusVisibleInAddressAssignmentCondition
TestAddressPool_ExplicitAddressRequest
TestAddressPool_AddressInUseConflict
TestAddressPool_PoolExhausted
TestAddressPool_HostnameHolderKeepsAddress
TestAPI_EventStreamAndRoleEdits_FollowCallerPermissions
TestAPI_I18n_LanguagePref
TestAPI_I18n_NotifyLanguage
TestAPI_I18n_NotifyTestSendRateLimit
TestAPI_I18n_InstanceDefault
TestAPI_SecurityOverride_PermissionAndRootRule
TestAPI_RBAC_MCPTokenReads
TestE2E_ResticRepoReady
TestCISelection_AgentOnlyChange
TestCISelection_SentinelOnlyChange
TestCISelection_ChartChangeRunsEverySuite
TestCISelection_E2ETestFileSelectsItsTests
TestCISelection_UnmappedPathRunsEverything
TestCISelection_FullRunLabel
EOF
}

# TestAPI_EventStreamAndRoleEdits_FollowCallerPermissions sits in operator for
# the login budget, not by subject: api-roles is at its ceiling and api-rbac is
# over it. It costs +1 e2e-admin login plus one login as its own user.
# TestAPI_RBAC_MCPTokenReads (spec 037, T023) sits here for the same reason:
# +1 e2e-admin login plus one login as its own user (operator: 5 admin logins).

bucket_api_auth() { cat <<'EOF'
TestAPI_BootstrapAndLogin
TestAPI_LoginPrivacy
TestAPI_LoginTransportRefusalClassification
TestAPI_DynamicAuthProviders
TestAPI_AuditEmitsOnMutation
TestAPI_AuditPaginationAndFilter
TestAPI_LogoutInvalidatesSession
TestAPI_PasswordResetInvalidatesSession
TestAPI_OIDCHelmSeeded_AdminOnFirstLogin
TestAPI_OIDCHelmSeeded_DefaultRoleOnNoMapping
TestAPI_OIDCHelmSeeded_RoleReevaluatedOnGroupChange
TestAPI_I18n_AuthLocale
EOF
}

# TestAPI_I18n_AuthLocale (spec 019, T036) reads the pre-auth GET /auth/locale
# on a fresh install. It never logs in, so it spends no admin-login budget.

# The three TestAPI_OIDCHelmSeeded_* tests above spend 0 of this bucket's
# admin-login budget: they authenticate entirely as OIDC users against a
# fake in-cluster IdP (test/e2e/internal/fakeoidc), never as e2e-admin,
# and their one rate limiter (auth.OIDCCallbackLimiter, burst 10/min) is
# untouched by every other test in this bucket. See T049.
#
# WARNING: Do NOT move any test that writes helmOverride.roleMappings into
# api-auth — it overrides the Helm-seeded admin mapping at login time and
# would flake TestAPI_OIDCHelmSeeded_*.

# TestAPI_AuthConfig_RoleMappings belongs with auth by subject, but api-auth was
# already at its admin-login ceiling (per-user burst 6, 3/min, one shared IP per
# job) and a ninth login there made TestAPI_LogoutInvalidatesSession fail 429.
# It lives here, in a bucket that spent 4 admin logins before the tests below
# were added (see the running tally further down).
#
# WARNING: Do NOT move any test that writes helmOverride.roleMappings into
# api-auth — it overrides the Helm-seeded admin mapping at login time and
# would flake TestAPI_OIDCHelmSeeded_*.
#
# TestAPI_OIDCHelmOverride_EffectiveAtLoginTime writes helmOverride.roleMappings
# and must not share an api-auth bucket with TestAPI_OIDCHelmSeeded_* tests
# (separate CI job/cluster per bucket, so no conflict, but maintains login-budget discipline).
# It costs +1 admin login, bringing api-roles to 6 (up from the previous 5, after
# TestAPI_AuthConfig_RoleMappings was added above).
# Budget remains within the ~7 admin-logins-per-job ceiling.
#
# TestAPI_ThemePreferences (user theme preferences, contracts/user-preferences-api.md)
# lands here because api-auth is at its admin-login ceiling and this bucket had
# headroom when it was added (before the ceiling note below): it costs +1
# e2e-admin login (to create its own viewer user) plus one login under a fresh
# UnixNano username, bringing api-roles to 7. Parallel role and preference
# tests share a 60-write burst per IP. Their authenticated clients honor
# Retry-After on 429 for up to 90 seconds and check the final status.
#
# api-roles is now at 7 admin logins — the documented ~7/job ceiling — with no
# headroom left. A new admin-login test does not belong in this bucket; route
# it elsewhere or add a new bucket instead.
bucket_api_roles() { cat <<'EOF'
TestAPI_CustomRole_Lifecycle
TestAPI_BuiltinRole_Immutable
TestAPI_PerNamespaceBinding_GrantsScopedAccess
TestAPI_OwnerCollaboratorAccess
TestAPI_AuthConfig_RoleMappings
TestAPI_OIDCHelmOverride_EffectiveAtLoginTime
TestAPI_ThemePreferences
EOF
}

bucket_api_rbac() { cat <<'EOF'
TestAPI_RBAC_ViewerCannotMutate
TestAPI_RBAC_ViewerCannotMutate_Matrix
TestAPI_RBAC_OperatorCanWriteServers_NotUsers
TestAPI_RBAC_OperatorCannotReachCaptures
TestAPI_RBAC_AdminCanReachAll
TestAPI_OperatorCannotInviteUsers
TestAPI_LifecycleClone
TestAPI_LifecycleNotFound
EOF
}

bucket_api_agent() { cat <<'EOF'
TestAPI_AgentFilesRoundTrip
TestAPI_AgentPlayers
TestAPI_AgentUnreachable
TestAPI_ConsolePTYRoundTrip
TestAPI_LogsTailWS
TestAPI_LifecycleStartStop
TestAPI_LifecycleRestart
EOF
}

# TestAPI_OwnerOnlyServerOperations_RequireOwnerOrAdmin lives here for the
# login budget, not by subject: api-roles is at its ceiling. It costs +1
# e2e-admin login (bringing api-mods to 6) plus one login as its own
# operator-role user.
# TestAPI_BootstrapAdminForceEndsExistingSessions now costs +1 e2e-admin
# login (for cleanup) plus one login as its own throwaway account (a fresh
# per-username bucket, one slot of the job's shared per-IP budget). This
# brings api-mods to 7.
bucket_api_mods() { cat <<'EOF'
TestAPI_ModManifestInstallUpgrade
TestAPI_ModManifestInstallUpgrade_RetryConditions
TestAPI_ModUpload
TestAPI_ModArchiveConfinement_PathTraversalRejected
TestAPI_ModArchiveConfinement_SymlinkEscapeRejected
TestAPI_ModArchiveConfinement_ValidArchiveExtracts
TestAPI_OwnerOnlyServerOperations_RequireOwnerOrAdmin
TestAPI_BootstrapAdminForceEndsExistingSessions
EOF
}

bucket_ratelimit() { cat <<'EOF'
TestAPI_LoginRateLimit
EOF
}

# bot-fast is a DIFFERENT set from fastGameSet (gamebot_helpers_e2e_test.go).
# fastGameSet is the default game scope for a manual/local
# GAMEPLANE_E2E_GAME_BOT=1 run with GAMEPLANE_E2E_GAMES unset: minecraft-java,
# terraria, factorio, garrys-mod, tmodloader, beammp, minecraft-bedrock,
# core-keeper, vintage-story (nine games). bot-fast is
# the narrower CI bucket below: only eight of those nine games (minecraft-java,
# terraria, factorio, tmodloader, garrys-mod, minecraft-bedrock, core-keeper, vintage-story) plus the wake-on-connect tests
# and Project Zomboid's join test, which CI puts in scope by name.
# beammp is in fastGameSet but is bucketed under
# bot-heavy instead, mainly to stay within the GitHub runner's disk budget in
# CI — see the bot-heavy comments below for the per-game rationale.
bucket_bot_fast() { cat <<'EOF'
TestGameServer_MinecraftJavaBot_Joined
TestGameServer_TerrariaBot_Joined
TestGameServer_FactorioBot_Joined
TestGameServer_TModLoaderBot_Joined
TestGameServer_GarrysModBot_Joined
TestGameServer_MinecraftBedrockBot_Joined
TestGameServer_CoreKeeperBot_Query
TestGameServer_VintageStory_RCON
TestGameServer_VintageStoryBot_Joined
TestGameServer_ProjectZomboidBot_Joined
TestGameServer_WakeOnConnect_PingDoesNotWake
TestGameServer_WakeOnConnect_LoginWakes
TestColdWakeFleet_ConcurrentJoins
TestGameServer_WakeOnConnect_UnarmedNoSentinel
TestGameServer_Modpack_CurseForgeThenModrinth
TestGameServer_Modpack_PinSurvivesRestarts
TestGameServer_Modpack_RemoveKeepsWorld
EOF
}

# The three TestGameServer_Modpack_* tests (spec 035: T017, T031, T040) boot a
# real itzg Minecraft server with a CurseForge or Modrinth pack, so they sit
# here with the other real-Minecraft tests. Every bot-fast test runs on its own
# runner (hack/ci_scope.py bots), so each one's single admin login spends a
# fresh login budget; none of the api buckets has headroom. They need public
# egress to CurseForge and Modrinth and the module 2.13.0 providers block.

# Games with heavy resource requirements, excluded from default CI execution.
# This bucket is DELIBERATELY never run in CI — not on PRs, not nightly, not
# on `schedule:`, not via `workflow_dispatch:`. It is validated only by a
# maintainer hand-run with `GAMEPLANE_E2E_GAMES=all`. Do not add CI jobs or
# workflows that execute this bucket; that would defeat its purpose.
#
# IMPORTANT: A test being bucketed (listed here) is NOT evidence it runs in
# CI. This bucket is bucketed for discovery and audit purposes but is never
# executed by the default job. The distinction between "bucketed" and
# "executed in CI" is load-bearing — it prevents silent test loss while
# acknowledging resource constraints that prevent CI execution.
# Why each of these is excluded from default CI execution (FR-003):
#   TestGameServer_ArkBot_Query: 30Gi persistent storage + multi-GB container image
#   TestGameServer_CS2Bot_Query: 60Gi storage requirement (image docs minimum); GitHub runner ~14GB disk insufficient
#   TestGameServer_DayZBot_Query: 40Gi storage + ~10GB+ SteamCMD re-download on each restart
#   TestGameServer_DontStarveTogetherBot_Query: Modest alone (5Gi storage, 1Gi memory) but cumulative with heavier games
#   TestGameServer_EnshroudedBot_Query: 25Gi storage + sustained memory (8Gi requests, 16Gi limits)
#   TestGameServer_PalworldBot_Query: 20Gi storage + multi-GB SteamCMD download on first boot
#   TestGameServer_ProjectZomboidBot_Query: 15Gi storage + 4Gi memory requests
#   TestGameServer_RustBot_Query: 10Gi storage + 4Gi memory requests
#   TestGameServer_SatisfactoryBot_Query: 25Gi storage + multi-GB SteamCMD download on first boot
#   TestGameServer_SevenDaysToDieBot_Joined: 55Gi combined storage (10Gi saves + 45Gi install) — largest single footprint
#   TestGameServer_ValheimBot_Query: 5Gi storage but ~12GB SteamCMD download on first boot (exceeds runner disk)
#   TestGameServer_VRisingBot_Query: 20Gi storage + Wine/Ubuntu base image overhead
#   TestGameServer_FiveM_Persistence: 10Gi storage + embedded txAdmin database (exceeds runner disk)
#   TestGameServer_ArkSurvival_ClusterPersistence: 35Gi storage + cluster-travel multi-shard footprint
#   TestGameServer_TeamFortress2_RCON: 15Gi storage + SteamCMD download (exceeds runner disk)
#   TestGameServer_Squad_RCON: 40Gi storage + SteamCMD download (exceeds runner disk)
#   TestGameServer_TModLoader_Mods: Multi-GB tModLoader/.NET image download and persistent mod storage
#   TestGameServer_DayZ_Workshop: 40Gi storage + SteamCMD workshop download (exceeds runner disk)
#   TestGameServer_ArkSurvivalEvolvedBot_Query: 30Gi storage + SteamCMD download (exceeds runner disk)
#   TestGameServer_ArmaReforgerBot_Query: 25Gi storage + SteamCMD download (exceeds runner disk)
#   TestGameServer_BeamMPBot_Query: 5Gi storage + vehicle assets overhead (exceeds runner disk)
#   TestGameServer_EuroTruckSimulator2Bot_Query: 5Gi storage + SteamCMD download (exceeds runner disk)
#   TestGameServer_FarmingSimulator25Bot_Query: 20Gi storage + Wine/Xvfb overhead (exceeds runner disk)
#   TestGameServer_FiveMBot_Query: 10Gi storage + embedded txAdmin database (exceeds runner disk)
#   TestGameServer_Left4Dead2Bot_Joined: ~10GB container image (exceeds runner disk)
#   TestGameServer_MountAndBlade2BannerlordBot_Query: 15Gi storage + SteamCMD download (exceeds runner disk)
#   TestGameServer_NuclearOptionBot_Query: 8Gi memory requests (16Gi limits) + SteamCMD download
#   TestGameServer_SquadBot_Query: 40Gi storage + SteamCMD download (exceeds runner disk)
#   TestGameServer_TeamFortress2Bot_Joined: 20Gi storage + SteamCMD download (exceeds runner disk)
#   TestGameServer_TheIsleBot_Query: 20Gi storage + UE4 + SteamCMD download (exceeds runner disk)
#   TestGameServer_MinecraftJavaCustomVersionBot_Joined: a second real Minecraft boot (spec 050), kept off the bot-fast runners
#   TestGameServer_ConanExilesBot_Query: 40Gi storage + 10Gi memory requests (exceeds runner memory)
#   TestGameServer_UnturnedBot_Query: needs a Steam Game Server Login Token, which CI does not have
bucket_bot_heavy() { cat <<'EOF'
TestGameServer_ArkBot_Query
TestGameServer_ArkSurvivalEvolvedBot_Query
TestGameServer_ArkSurvival_ClusterPersistence
TestGameServer_ArmaReforgerBot_Query
TestGameServer_BeamMPBot_Query
TestGameServer_ConanExilesBot_Query
TestGameServer_CS2Bot_Query
TestGameServer_DayZBot_Query
TestGameServer_DayZ_Workshop
TestGameServer_DontStarveTogetherBot_Query
TestGameServer_EnshroudedBot_Query
TestGameServer_EuroTruckSimulator2Bot_Query
TestGameServer_FarmingSimulator25Bot_Query
TestGameServer_FiveMBot_Query
TestGameServer_FiveM_Persistence
TestGameServer_Left4Dead2Bot_Joined
TestGameServer_MinecraftJavaCustomVersionBot_Joined
TestGameServer_MountAndBlade2BannerlordBot_Query
TestGameServer_NuclearOptionBot_Query
TestGameServer_PalworldBot_Query
TestGameServer_ProjectZomboidBot_Query
TestGameServer_RustBot_Query
TestGameServer_SatisfactoryBot_Query
TestGameServer_SevenDaysToDieBot_Joined
TestGameServer_SquadBot_Query
TestGameServer_Squad_RCON
TestGameServer_TeamFortress2Bot_Joined
TestGameServer_TeamFortress2_RCON
TestGameServer_TheIsleBot_Query
TestGameServer_TModLoader_Mods
TestGameServer_UnturnedBot_Query
TestGameServer_ValheimBot_Query
TestGameServer_VRisingBot_Query
EOF
}

# Needs a SECOND kind cluster (dual-cluster ?cluster= dispatch + scoped
# RBAC), which none of the other buckets' single-cluster jobs provide — see
# multicluster_e2e_test.go's package doc. Its own dedicated CI job
# (e2e-multicluster) brings up both clusters before running it.
#
# TestAPI_AccountRemoval_RevokesSharesAndAllowsSSOReprovision,
# TestAPI_ModuleUpload_ExtractionStaysWithinBudget, TestAPI_I18n_ProblemJSON
# and TestAPI_I18n_ModuleLocales live here for the login budget, not by
# subject: api-mods is at its ~7 e2e-admin-login ceiling. Each costs +1
# e2e-admin login (account removal also uses fake-OIDC sign-ins, which every
# e2e.sh cluster deploys), and TestAPI_I18n_ProblemJSON costs one admin login,
# one viewer login and one failed-login pair, bringing this job to 5 admin
# logins (ceiling ~7). TestAPI_I18n_LanguagePref (T035),
# TestAPI_I18n_NotifyLanguage (T062) and TestAPI_I18n_InstanceDefault (T092)
# sit in operator for the same login-budget reason: two more admin logins here
# made TestAPI_I18n_ProblemJSON's failed-login pair hit 429. They cost one
# e2e-admin login each, plus one viewer login for T092 (operator: 4 admin
# logins with the EventStream test). All run against the primary cluster. api-auth,
# api-roles, api-mods, api-rbac and api-agent are at their ceilings (see their
# comments); do not add to them.
#
# TestAPI_SSORoleRules (spec 034, T048) lives here for the same reason: it
# costs +1 e2e-admin login, bringing this job to 6 (ceiling ~7), plus 8 fake-IdP
# sign-ins on its own dashboard provider (OIDCCallbackLimiter, per client IP,
# burst 10, 10/min refill, retried on 429). With the account-removal test's 2
# Helm sign-ins (not retried) the bucket makes 10 callbacks, exactly the burst:
# do not add SSO sign-ins to this bucket. It is the only test in this bucket that writes
# /admin/config/auth (and /admin/config/general, only when the External URL is
# empty), and never writes helmOverride, so it cannot disturb the Helm provider
# that TestAPI_AccountRemoval_RevokesSharesAndAllowsSSOReprovision signs in
# through.
#
# TestMultiCluster_TokenRemoteGrant (spec 037 T039, plus spec 040 T052 as its
# sftp-remote-endpoint subtest on the same admin login) costs +1 e2e-admin
# login plus one login as its own user, bringing this job to 7 admin logins,
# the ceiling: do not add admin logins to this bucket. Run in parallel, its two
# logins made TestAPI_I18n_ProblemJSON's failed-login pair hit 429, so it runs
# non-parallel (before the parallel batch) and waits for the limiter to refill.
bucket_multicluster() { cat <<'EOF'
TestAPI_AccountRemoval_RevokesSharesAndAllowsSSOReprovision
TestAPI_ModuleUpload_ExtractionStaysWithinBudget
TestAPIClient_MutationRetry
TestAPI_I18n_ProblemJSON
TestAPI_I18n_ModuleLocales
TestAPI_SSORoleRules
TestMultiCluster_ClusterDispatchAndScopedRBAC
TestMultiCluster_GatewayParity
TestMultiCluster_TokenRemoteGrant
TestMultiCluster_UpgradeSplit
EOF
}

# Needs a cluster seeded with the PREVIOUS RELEASE's published chart and GHCR
# images (deploy/kind/upgrade.sh), which no other bucket's job provides — they
# all install the working-tree chart. The test then helm-upgrades that release
# to the working tree, so it also cannot share a cluster with anything else.
# Its own dedicated CI job (e2e-upgrade) sets this up.
bucket_upgrade() { cat <<'EOF'
TestUpgrade_FromPreviousRelease
TestUpgrade_KeepsSQLiteByDefault
EOF
}

# Same start, on a cluster of its own: the test turns every optional feature on
# in the published release and upgrades across the split into add-on charts
# (spec 058). The e2e-upgrade job sets it up with GAMEPLANE_UPGRADE_ADDONS=1.
# One admin login.
bucket_upgrade_split() { printf '%s\n' TestUpgrade_SplitCharts; }

# The same start from the first public release (v0.2.0-beta.3), with the two
# stops the upgrade guides ask for on the way to the working tree: v0.6.5 and
# v0.7.0. Set up like upgrade-split. Two logins per stop.
bucket_upgrade_first_release() { printf '%s\n' TestUpgrade_FromFirstRelease; }

# Runs alone after the normal PostgreSQL API buckets: upgrades the populated
# release and stops/restores its database. No parallel tests may share it.
bucket_postgres_availability() { cat <<'EOF'
TestUpgrade_PostgresAvailability
EOF
}

bucket_postgres_pitr() { printf '%s\n' TestPanel_PostgresPointInTimeRecovery; }
# Starts from the previous PUBLISHED release on PostgreSQL; owns its cluster.
bucket_postgres_upgrade() { printf '%s\n' TestUpgrade_PostgresFromPreviousRelease; }
bucket_postgres_ha() { printf '%s\n' TestPanel_PostgresActiveActiveFailover; }

# One sequential lifecycle test that runs `helm upgrade --reuse-values` (1m
# report interval, dashboard token, public summary, no per-source ingest
# limit) on its own bucket cluster, so it must not share a cluster with other
# tests. It makes ONE admin login (budget: 2 or fewer). Spec 022 research R17.
bucket_telemetry() { cat <<'EOF'
TestTelemetryLifecycle
EOF
}

# optional-components owns its cluster: TestOptionalComponents_Lifecycle runs
# `helm upgrade --reuse-values` and installs the MCP server and audit syslog
# bridge add-ons, so it owns the bucket's cluster. Login budget: 2 (one admin, one
# restricted user). The bucket's other tests are non-parallel, so Go runs them
# before the parallel lifecycle test resumes, and each puts the release back to
# its default state on cleanup:
# TestOptionalComponents_MCPScope installs the MCP server add-on itself, scales the
# API to 0 and back, uninstalls the add-on again, and makes no logins.
# TestOptionalComponents_S3AuditDelivery points the API's S3 audit sink at an
# in-cluster MinIO (fixtures/s3-store.yaml), checks the uploaded objects, then
# takes the store down, restarts the API and brings the store back without its
# bucket: every event must still arrive. It makes no logins: its audit events
# are 8 unauthenticated requests refused with 401.
bucket_optional_components() { cat <<'EOF'
TestOptionalComponents_Lifecycle
TestOptionalComponents_MCPScope
TestOptionalComponents_S3AuditDelivery
EOF
}

# recovery owns a separate standalone API/database/key in a unique namespace.
# Zero shared panel logins; the fixture has its own login limiter and storage.
bucket_recovery() { cat <<'EOF'
TestPanel_OfflineRecovery
TestAPIClient_DoContextResponseBody
TestAPIClient_ExtractIntField
EOF
}

# Dedicated release: enables real PSA enforcement and privileged diagnostics.
bucket_restricted_workloads() { cat <<'EOF'
TestRestrictedWorkloads_NodeCaptureAndTokenRotation
TestRestrictedWorkloads_ImageDefaultUser
EOF
}

# capture-overhead is kept OUT of bot-fast on purpose: bot-fast's matrix legs
# are blocking, while this bucket feeds the non-blocking e2e-capture-overhead
# job (continue-on-error, never blocks a merge — spec 007 OD-1) and runs only
# on master pushes or PRs that touch the capture path or the probe (OD-2). It
# is a gross-regression guard, not SC-002 certification.
bucket_capture_overhead() { cat <<'EOF'
TestGameServer_CaptureOverhead_Joined
EOF
}

# Tests that exist in the suite but deliberately run in NO bucket. Every
# entry needs a reason; `verify` fails on any unlisted stray so additions
# here are a conscious, reviewed act. Currently empty.
bucket_wake_hostport() { cat <<'EOF'
TestGameServer_HostportWakeStableEndpoint
EOF
}

bucket_management_placement() { cat <<'EOF'
TestManagementPlacementAndDisruption
TestGameWorkerPoolAndQuota
TestAuxiliaryWorkersAndWakeHandoff
EOF
}

bucket_backup_preparation() { cat <<'EOF'
TestBackup_PreparationAndSameNodeCopy
TestBackupRestore_LifecycleAnnotationAdmission
EOF
}

# backup-archives (spec 041) gets its own job so its restic backups, staging
# claims and upload restores cannot disturb the operator bucket's parallel
# servers. Admin logins: two (one per test), plus one viewer-role login in
# TestBackupArchives_Download. amd64 only, like sftp.
bucket_backup_archives() { cat <<'EOF'
TestBackupArchives_Download
TestBackupArchives_UploadRestore
EOF
}

# TestGameServer_Modpack_BlockedModManualDownload (spec 035, T046) is excluded
# from every CI bucket: its last step needs a jar the operator downloads by
# hand in a browser (CurseForge serves a blocked mod only to a browser
# session), and it skips unless GAMEPLANE_E2E_CF_BLOCKED_* is set.
# TestGameServer_Modpack_FTBInstall (spec 035, T052) is excluded because even
# the smallest modern FTB pack is ~170 MB of mods plus a heavy first boot,
# which exceeds the CI runner budget. Both are hand runs only.
unbucketed() { cat <<'EOF'
TestGameServer_Modpack_BlockedModManualDownload
TestGameServer_Modpack_FTBInstall
EOF
}

bucket_monitoring() { cat <<'EOF'
TestMonitoring_DiscoveryPerformanceAndPolicy
EOF
}

bucket_network_isolation() {
	printf '%s\n' TestNetworkIsolation_EnforcedAndUpgrade TestNetworkIsolation_ProbeOutput TestNetworkIsolation_BundledDatabase \
		TestNetworkIsolation_InClusterGatewayAndRepository TestAddon_NetworkRules
}

# standalone owns its cluster (spec 025 OD-7): TestStandalone_HelmPanelLifecycle
# installs the chart's panel-only profile as a second Helm release in the fixed
# namespace e2e-standalone-panel and registers this Kind cluster as its remote.
# Zero shared panel logins; the standalone panel has its own login limiter
# (3 logins). TestStandalone_ThemeSourceInstall (spec 043) installs a second
# panel-only release e2e-standalone-themes in its own namespace, pushes theme
# packages to the in-cluster test registry and signs in once against that
# panel's own limiter.
bucket_standalone() { cat <<'EOF'
TestStandalone_HelmPanelLifecycle
TestStandalone_ThemeSourceInstall
TestBundledDB_MissingCloudNativePG
TestDatabaseChoice_WithoutCloudNativePG
EOF
}

# sftp owns its cluster: TestSFTP_Lifecycle installs the SFTP add-on beside the
# bucket's panel, so it cannot share a cluster with other tests.
# TestSFTP_UpgradeSplit (spec 058) is not parallel, so it runs first: it moves
# SFTP from the main release to the add-on, makes no login, and uninstalls the
# add-on again.
# Admin logins: one. SFTP logins share the auth limiter; see the test's doc
# comment for the per-user budget. amd64 only, like standalone.
bucket_sftp() { cat <<'EOF'
TestSFTP_UpgradeSplit
TestSFTP_Lifecycle
EOF
}

# themes (spec 043): theme marketplace against the in-cluster test registry.
# Its own cluster, so the theme pushes and cosign Jobs never wait on module
# tests. Login tally: TestAPI_ThemeMarketplaceLifecycle = 3 (e2e-admin, user A,
# user B), bucket total 3 of the ~7 ceiling. amd64 only, like sftp.
bucket_themes() { cat <<'EOF'
TestAPI_ThemeMarketplaceLifecycle
EOF
}

# dns (spec 046): DNS record managers. Owns its cluster like sftp: the first
# TestDNS_* test installs the DNS add-on chart gameplane-dns (hub, rfc2136 and
# zone managers) and brings up the BIND fixture from testdata/dns/.
# TestDNS_UpgradeSplit (spec 058) is not parallel, so it runs before the rest:
# it starts from a release that rendered DNS itself, moves it to the add-on,
# and leaves that add-on for the others. The cloud provider tests skip unless their DNS_E2E_* secrets
# are set. TestDNS_MinecraftJavaSRVJoin_Joined needs GAMEPLANE_E2E_GAME_BOT=1
# (the CI leg sets it). Login tally: one e2e-admin login for the shared
# fixture, one for the publish permission test and one per provider test that
# runs, at most 5 of the ~7 ceiling.
# amd64 only, like sftp.
bucket_dns() { cat <<'EOF'
TestDNS_UpgradeSplit
TestDNS_RecordManagers
TestDNS_PublishPermission
TestDNS_MinecraftJavaSRVJoin_Joined
TestDNS_ProviderCloudflare
TestDNS_ProviderOVH
TestDNS_ProviderHetzner
EOF
}

# bundled-db (spec 055) owns a kind cluster with three workers, CloudNativePG
# (deploy/kind/cnpg.sh) and a release whose panel database the chart created
# (profile bundled-db of deploy/kind/e2e.sh). The tests run one after another,
# in this order: they kill database Pods, stop workers with `docker pause` and
# uninstall the release, so they run only with GAMEPLANE_E2E_BUNDLED_DB=1.
# TestBundledDB_UninstallKeepsDatabase replaces the API Pod and comes after
# the drills that need the first one. TestStandaloneBundledDB_Lifecycle
# installs a panel-only release with its own database in e2e-standalone-panel.
# TestBundledDB_Backup restores a backup, which starts a new API Pod, and
# TestBundledDB_Recovery deletes the database twice and restores it with the
# commands of docs/panel-recovery.md, the second time from an S3 server in
# the cluster; it comes after every test that needs the first database.
# The profile installs the previous CloudNativePG version, so every test up to
# TestBundledDB_CloudNativePGUpgrade runs on the oldest supported one; that
# test upgrades to the pinned version under writes. TestBundledDB_RenewedCA
# comes after it: it replaces the certificate authority by deleting its
# Secret, and only CloudNativePG 1.31 issues the server certificate again
# for a new authority (1.30 looks at the expiry date alone, which is enough
# for its own renewal, where the authority keeps its key). TestBundledDB_ImageUpdate
# replaces the image of the copies and TestBundledDB_PostgresVersion moves a
# second panel, in e2e-db-version, from PostgreSQL 17 to 18 and back.
# TestBundledDB_GrowsWithMachines starts a third panel, in e2e-db-grow, with
# one copy while two workers take no Pods, then grows it to three.
# Login tally: eleven e2e-admin logins over about an hour, five of them
# against an API Pod that just started, and one against the standalone
# panel's own limiter. amd64 only, like sftp.
bucket_bundled_db() { cat <<'EOF'
TestBundledDB_Backup
TestBundledDB_NewInstall
TestBundledDB_SurvivesLosingCopies
TestBundledDB_UninstallKeepsDatabase
TestBundledDB_Recovery
TestBundledDB_ImageUpdate
TestBundledDB_PostgresVersion
TestBundledDB_GrowsWithMachines
TestBundledDB_CloudNativePGUpgrade
TestBundledDB_RenewedCA
TestStandaloneBundledDB_Lifecycle
EOF
}

# bundled-db-single (spec 055 US4) is the homelab case: a default one-node
# kind cluster with CloudNativePG added (deploy/kind/cnpg.sh), on amd64 and
# arm64. The test installs a panel-only release with its own database in
# e2e-db-single and makes the node unschedulable for a moment, so it runs
# alone and only with GAMEPLANE_E2E_BUNDLED_DB=1. TestDatabaseChoice_ renders
# and installs panels that name no database, in namespaces of their own. One
# login each for the last two, against their own limiters.
bucket_bundled_db_single() { cat <<'EOF'
TestBundledDB_SingleMachine
TestDatabaseChoice_LiveCluster
TestDatabaseChoice_NewInstall
TestDatabaseChoice_SQLiteVolumeSurvivesUninstall
EOF
}

# The features-* buckets close the gaps that test/e2e/features.json lists: each
# test covers claims of FEATURES.md that no older test proves. They are ordinary
# buckets, so a change to a component runs every one of its tests here as well.
# featureAdmin (feature_helpers_e2e_test.go) shares one admin session in each
# bucket, so the login budget only pays for the users a test signs in itself.
# deploy/kind/features.sh installs what a bucket needs beside the default chart.

# features-servers: Game servers: console protocols, files, mods, players, clones and events.
# FeatureServers_Namespaces and _StandaloneRegistryKeys change or add a Helm
# release and do not run in parallel. Downloads come from the public registries.
bucket_features_servers() { cat <<'EOF'
TestFeatureServers_Clone
TestFeatureServers_ConsoleProtocols
TestFeatureServers_EventsAndPhase
TestFeatureServers_Files
TestFeatureServers_GracefulStop
TestFeatureServers_KeyedRegistries
TestFeatureServers_Logs
TestFeatureServers_ModUpdates
TestFeatureServers_Modpack
TestFeatureServers_Namespaces
TestFeatureServers_OwnershipAndDelegation
TestFeatureServers_PTYActions
TestFeatureServers_Players
TestFeatureServers_Registries
TestFeatureServers_SettingsConfig
TestFeatureServers_StandaloneRegistryKeys
TestFeatureServers_SteamNames
TestFeatureServers_Wipe
EOF
}

# features-content: Modules, module sources, schedules, backup repositories and the Helm
# options. Needs the `modules` submodule, oras, cosign and python3 with PyYAML.
bucket_features_content() { cat <<'EOF'
TestFeatureContent_ActionInputValidation
TestFeatureContent_BackupQuiesceDefault
TestFeatureContent_EditorSchemas
TestFeatureContent_GitSource
TestFeatureContent_GpModuleCLI
TestFeatureContent_HTTPArchiveSource
TestFeatureContent_HelmDashboard
TestFeatureContent_HelmOptions
TestFeatureContent_ModuleSpecs
TestFeatureContent_PublishSignedBundle
TestFeatureContent_ResticRepositories
TestFeatureContent_ReusedClaims
TestFeatureContent_ScheduleTimesAndKeepAll
TestFeatureContent_TemplateInUse
TestFeatureContent_UnreachableSourceModule
TestFeatureContent_VersionLoaderSwitch
EOF
}

# features-network: Addresses, tunnels, DNS, idle sleep and wake. Runs on Cilium; the idle
# tests wait out the real five-minute floor.
bucket_features_network() { cat <<'EOF'
TestFeatureNetwork_AddressManagers
TestFeatureNetwork_ClusterIPAndNodePort
TestFeatureNetwork_DNS
TestFeatureNetwork_IdleSleepAndWake
TestFeatureNetwork_IdleStaleHeartbeat
TestFeatureNetwork_SourceRanges
TestFeatureNetwork_TunnelWhileAsleep
TestFeatureNetwork_WakeProtocols
TestFeatureNetwork_WakeWindows
EOF
}

# features-alerts: Notifications, telemetry, metrics and system logs, with a real Prometheus.
bucket_features_alerts() { cat <<'EOF'
TestFeatureAlerts_BundledReceiver
TestFeatureAlerts_Metrics
TestFeatureAlerts_MonitoringObjects
TestFeatureAlerts_Notifications
TestFeatureAlerts_StandaloneTelemetryProvider
TestFeatureAlerts_SystemLogs
TestFeatureAlerts_TelemetryReport
EOF
}

# features-access: Sign-in, sharing, audit, network policies and release keys. Adds a second
# panel-only release in e2e-features-access.
bucket_features_access() { cat <<'EOF'
TestFeatureAccess_AccountRemoval
TestFeatureAccess_AuditSinksAndScopes
TestFeatureAccess_AuditTrail
TestFeatureAccess_CSRF
TestFeatureAccess_ControlPlaneHardening
TestFeatureAccess_GameSidecars
TestFeatureAccess_IsolatedPanel
TestFeatureAccess_PasswordRedaction
TestFeatureAccess_PrimaryAdminOnly
TestFeatureAccess_ReleaseKeyChain
TestFeatureAccess_ShareFollowsCreator
TestFeatureAccess_SignInSettings
TestFeatureAccess_Syslog
TestFeatureAccess_ThemeHTTPSource
TestFeatureAccess_TrustedProxy
TestFeatureAccess_UnlabelledSecrets
EOF
}

# features-clusters: Several sites and the standalone panel. Needs two kind clusters and
# docker compose, like the multicluster bucket.
bucket_features_clusters() { cat <<'EOF'
TestFeatureClusters_ClusterOps
TestFeatureClusters_ComposeBinding
TestFeatureClusters_DialGuard
TestFeatureClusters_FleetAcrossSites
TestFeatureClusters_Gateway
TestFeatureClusters_Inventory
TestFeatureClusters_ModWrites
TestFeatureClusters_ProvisionedKey
TestFeatureClusters_StandalonePanel
EOF
}

# features-storage: Backups from CSI volume snapshots, on the hostpath test driver.
bucket_features_storage() { cat <<'EOF'
TestFeatureStorage_VolumeSnapshotBackup
EOF
}

# addons owns its cluster: one test uninstalls and reinstalls an add-on
# release (spec 058) that other buckets rely on, the others install
# panel-only releases in their own namespaces and upgrade them across the split.
# Two admin logins and one of a user without rights.
bucket_addons() { cat <<'EOF'
TestAddon_TelemetryReceiver_InstallRemove
TestAddon_UpgradeSplit_TelemetryReceiver
TestAddon_UpgradeSplit_NothingToMove
TestAddon_UpgradeSplit_PartFails
TestAddon_UpgradeSplit_Monitoring
TestAddon_Monitoring_InstallRemove
TestAddon_UpgradeSplit_Everything
TestAddon_VersionBehind
TestAddon_PanelInstall
TestEmbeddedChart_Applies
EOF
}

# internal-tls (spec 057) owns its cluster: it installs the SFTP and syslog
# bridge add-ons, records the traffic between the Pods and replaces the
# install's CA, which takes about 11 minutes. Four admin logins, two of them
# over SFTP. amd64 only: nothing in it depends on the processor.
bucket_internal_tls() { cat <<'EOF'
TestInternalTLS_InUse
EOF
}

bucket_names() {
	printf '%s\n' operator api-auth api-roles api-rbac api-agent api-mods ratelimit bot-fast bot-heavy multicluster upgrade upgrade-split upgrade-first-release postgres-availability postgres-pitr postgres-upgrade postgres-ha telemetry capture-overhead optional-components restricted-workloads wake-hostport network-isolation management-placement backup-preparation backup-archives monitoring recovery standalone sftp themes dns addons bundled-db bundled-db-single internal-tls features-servers features-content features-network features-alerts features-access features-clusters features-storage
}

list_bucket() {
	case "$1" in
	operator) bucket_operator ;;
	api-auth) bucket_api_auth ;;
	api-roles) bucket_api_roles ;;
	api-rbac) bucket_api_rbac ;;
	api-agent) bucket_api_agent ;;
	api-mods) bucket_api_mods ;;
	ratelimit) bucket_ratelimit ;;
	bot-fast) bucket_bot_fast ;;
	bot-heavy) bucket_bot_heavy ;;
	multicluster) bucket_multicluster ;;
	upgrade) bucket_upgrade ;;
	upgrade-split) bucket_upgrade_split ;;
	upgrade-first-release) bucket_upgrade_first_release ;;
	postgres-availability) bucket_postgres_availability ;;
	postgres-pitr) bucket_postgres_pitr ;;
	postgres-upgrade) bucket_postgres_upgrade ;;
	postgres-ha) bucket_postgres_ha ;;
	telemetry) bucket_telemetry ;;
	capture-overhead) bucket_capture_overhead ;;
	optional-components) bucket_optional_components ;;
	wake-hostport) bucket_wake_hostport ;;
	network-isolation) bucket_network_isolation ;;
	restricted-workloads) bucket_restricted_workloads ;;
	management-placement) bucket_management_placement ;;
	backup-preparation) bucket_backup_preparation ;;
	backup-archives) bucket_backup_archives ;;
	recovery) bucket_recovery ;;
	standalone) bucket_standalone ;;
	sftp) bucket_sftp ;;
	themes) bucket_themes ;;
	dns) bucket_dns ;;
	addons) bucket_addons ;;
	bundled-db) bucket_bundled_db ;;
	bundled-db-single) bucket_bundled_db_single ;;
	internal-tls) bucket_internal_tls ;;
	monitoring) bucket_monitoring ;;
	features-servers) bucket_features_servers ;;
	features-content) bucket_features_content ;;
	features-network) bucket_features_network ;;
	features-alerts) bucket_features_alerts ;;
	features-access) bucket_features_access ;;
	features-clusters) bucket_features_clusters ;;
	features-storage) bucket_features_storage ;;
	*)
		echo "unknown bucket: $1 (known: $(bucket_names | tr '\n' ' '))" >&2
		exit 2
		;;
	esac
}

regex_bucket() {
	printf '^(%s)$\n' "$(list_bucket "$1" | paste -sd'|' -)"
}

suite_tests() {
	# Every e2e test lives flat in this directory behind the same
	# `//go:build e2e` tag, so a file grep is an exact inventory and
	# needs no Go toolchain. TestMain is the harness, not a test.
	grep -hoE '^func Test[A-Za-z0-9_]+' ./*_test.go |
		sed 's/^func //' |
		grep -vx 'TestMain' |
		sort
}

verify() {
	local suite union dups missing stray fail=0
	suite=$(suite_tests)
	union=$( (bucket_names | while read -r b; do list_bucket "$b"; done; unbucketed) | sort)

	dups=$(printf '%s\n' "$union" | uniq -d)
	if [ -n "$dups" ]; then
		echo "FAIL: listed in more than one bucket:" >&2
		printf '%s\n' "$dups" >&2
		fail=1
	fi

	missing=$(comm -23 <(printf '%s\n' "$suite") <(printf '%s\n' "$union" | uniq))
	if [ -n "$missing" ]; then
		echo "FAIL: in the suite but in no bucket (add to a bucket in $0):" >&2
		printf '%s\n' "$missing" >&2
		fail=1
	fi

	stray=$(comm -13 <(printf '%s\n' "$suite") <(printf '%s\n' "$union" | uniq))
	if [ -n "$stray" ]; then
		echo "FAIL: bucketed but not found in the suite (deleted or renamed test?):" >&2
		printf '%s\n' "$stray" >&2
		fail=1
	fi

	if [ "$fail" -ne 0 ]; then
		exit 1
	fi
	echo "buckets OK: $(printf '%s\n' "$suite" | grep -c .) tests, all in exactly one bucket"
}

case "${1:-}" in
buckets) bucket_names ;;
list) list_bucket "${2:?usage: buckets.sh list <bucket>}" ;;
regex) regex_bucket "${2:?usage: buckets.sh regex <bucket>}" ;;
verify) verify ;;
*)
	sed -n '2,15p' "$0" | sed 's/^# \{0,1\}//'
	exit 2
	;;
esac
