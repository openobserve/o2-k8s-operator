package v1

// Condition and event reasons the operator sets. The list is API: add to it freely, never rename or remove a value.
const (
	ReasonAdopted                   = "Adopted"
	ReasonAlertCreated              = "AlertCreated"
	ReasonAlertDeleted              = "AlertDeleted"
	ReasonAlertInUse                = "AlertInUse"
	ReasonAlertNotReady             = "AlertNotReady"
	ReasonAlertUpdated              = "AlertUpdated"
	ReasonAllFieldsStored           = "AllFieldsStored"
	ReasonAmbiguousName             = "AmbiguousName"
	ReasonAnomalyAlertExists        = "AnomalyAlertExists"
	ReasonApplied                   = "Applied"
	ReasonApplyFailed               = "ApplyFailed"
	ReasonAssociationExists         = "AssociationExists"
	ReasonAwaitingDNS               = "AwaitingDNS"
	ReasonBudgetExhausted           = "BudgetExhausted"
	ReasonCheckFailed               = "CheckFailed"
	ReasonCheckRetrying             = "CheckRetrying"
	ReasonChildNotReady             = "ChildNotReady"
	ReasonClaimReleased             = "ClaimReleased"
	ReasonClaimed                   = "Claimed"
	ReasonClientError               = "ClientError"
	ReasonCloneIgnored              = "CloneIgnored"
	ReasonCompositeAlertExists      = "CompositeAlertExists"
	ReasonConfigError               = "ConfigError"
	ReasonConfigFound               = "ConfigFound"
	ReasonConfigInUse               = "ConfigInUse"
	ReasonConfigNotFound            = "ConfigNotFound"
	ReasonConfigNotPermitted        = "ConfigNotPermitted"
	ReasonConnectFailed             = "ConnectFailed"
	ReasonConnected                 = "Connected"
	ReasonConnectionError           = "ConnectionError"
	ReasonCreateFailed              = "CreateFailed"
	ReasonCreated                   = "Created"
	ReasonCreating                  = "Creating"
	ReasonCrossNamespaceNotAllowed  = "CrossNamespaceNotAllowed"
	ReasonDashboardInUse            = "DashboardInUse"
	ReasonDataRecent                = "DataRecent"
	ReasonDefaultToken              = "DefaultToken"
	ReasonDeleteFailed              = "DeleteFailed"
	ReasonDeleteRefused             = "DeleteRefused"
	ReasonDependenciesFound         = "DependenciesFound"
	ReasonDestinationInUse          = "DestinationInUse"
	ReasonDisabled                  = "Disabled"
	ReasonDiscoveryFailed           = "DiscoveryFailed"
	ReasonDomainExists              = "DomainExists"
	ReasonDomainReclaimed           = "DomainReclaimed"
	ReasonDowntimeExists            = "DowntimeExists"
	ReasonDowntimeKept              = "DowntimeKept"
	ReasonDowntimeStarted           = "DowntimeStarted"
	ReasonDrifted                   = "Drifted"
	ReasonDryRun                    = "DryRun"
	ReasonDuplicateIgnored          = "DuplicateIgnored"
	ReasonDuplicateSingleton        = "DuplicateSingleton"
	ReasonEndpointRefused           = "EndpointRefused"
	ReasonEnterpriseRequired        = "EnterpriseRequired"
	ReasonEvaluationFailed          = "EvaluationFailed"
	ReasonFeatureDisabled           = "FeatureDisabled"
	ReasonFieldsDropped             = "FieldsDropped"
	ReasonFieldsNotKept             = "FieldsNotKept"
	ReasonFinished                  = "Finished"
	ReasonFiring                    = "Firing"
	ReasonFleetConfigExists         = "FleetConfigExists"
	ReasonFleetExists               = "FleetExists"
	ReasonFleetInUse                = "FleetInUse"
	ReasonFolderError               = "FolderError"
	ReasonFolderExists              = "FolderExists"
	ReasonFolderNotEmpty            = "FolderNotEmpty"
	ReasonFunctionInUse             = "FunctionInUse"
	ReasonGetFailed                 = "GetFailed"
	ReasonGroupExists               = "GroupExists"
	ReasonInSync                    = "InSync"
	ReasonIncidentIntegrationExists = "IncidentIntegrationExists"
	ReasonIngestionTokenExists      = "IngestionTokenExists"
	ReasonIntegrationNotDeleted     = "IntegrationNotDeleted"
	ReasonInvalidReference          = "InvalidReference"
	ReasonInvalidSpec               = "InvalidSpec"
	ReasonKindDisabled              = "KindDisabled"
	ReasonLeftInOpenObserve         = "LeftInOpenObserve"
	ReasonListFailed                = "ListFailed"
	ReasonLookupFailed              = "LookupFailed"
	ReasonMoveFailed                = "MoveFailed"
	ReasonNameTaken                 = "NameTaken"
	ReasonNoData                    = "NoData"
	ReasonNoDependencies            = "NoDependencies"
	ReasonNoRecentData              = "NoRecentData"
	ReasonNoRulesSelected           = "NoRulesSelected"
	ReasonNotDeleted                = "NotDeleted"
	ReasonNotDisabled               = "NotDisabled"
	ReasonNotEvaluated              = "NotEvaluated"
	ReasonNotFiring                 = "NotFiring"
	ReasonNotMeasured               = "NotMeasured"
	ReasonObserveOnly               = "ObserveOnly"
	ReasonObserved                  = "Observed"
	ReasonOldCopyLeftInOpenObserve  = "OldCopyLeftInOpenObserve"
	ReasonOncallTeamExists          = "OncallTeamExists"
	ReasonOrgChangeFailed           = "OrgChangeFailed"
	ReasonOrgChangeWaiting          = "OrgChangeWaiting"
	ReasonOrgResolveFailed          = "OrgResolveFailed"
	ReasonOrgWideNotAllowed         = "OrgWideNotAllowed"
	ReasonOwnershipRuleExists       = "OwnershipRuleExists"
	ReasonPartiallySynced           = "PartiallySynced"
	ReasonPatternInUse              = "PatternInUse"
	ReasonPatternNotFound           = "PatternNotFound"
	ReasonPatternNotReady           = "PatternNotReady"
	ReasonPipelineInUse             = "PipelineInUse"
	ReasonPlanFailed                = "PlanFailed"
	ReasonPrometheusRuleCRDMissing  = "PrometheusRuleCRDMissing"
	ReasonPublished                 = "Published"
	ReasonReadbackFailed            = "ReadbackFailed"
	ReasonReclaimed                 = "Reclaimed"
	ReasonRecreateFailed            = "RecreateFailed"
	ReasonRecreated                 = "Recreated"
	ReasonReferenceInOtherOrg       = "ReferenceInOtherOrg"
	ReasonReferenceNotReady         = "ReferenceNotReady"
	ReasonRefused                   = "Refused"
	ReasonRegexPatternExists        = "RegexPatternExists"
	ReasonRestricted                = "Restricted"
	ReasonRestricting               = "Restricting"
	ReasonRoleExists                = "RoleExists"
	ReasonRoleRefInvalid            = "RoleRefInvalid"
	ReasonRoleRefNotReady           = "RoleRefNotReady"
	ReasonRulesUnavailable          = "RulesUnavailable"
	ReasonSLOAccessDenied           = "SLOAccessDenied"
	ReasonSLOExists                 = "SLOExists"
	ReasonSavedViewExists           = "SavedViewExists"
	ReasonSecretCheckFailed         = "SecretCheckFailed"
	ReasonSecretError               = "SecretError"
	ReasonSecretImmutable           = "SecretImmutable"
	ReasonSecretNotOwned            = "SecretNotOwned"
	ReasonSecretWriteForbidden      = "SecretWriteForbidden"
	ReasonSelfReference             = "SelfReference"
	ReasonServerChanged             = "ServerChanged"
	ReasonServerUnsupported         = "ServerUnsupported"
	ReasonServiceAccountExists      = "ServiceAccountExists"
	ReasonSettingsFailed            = "SettingsFailed"
	ReasonSilenced                  = "Silenced"
	ReasonSloNotReady               = "SloNotReady"
	ReasonSloRefFailed              = "SloRefFailed"
	ReasonStatusPageExists          = "StatusPageExists"
	ReasonStatusUnavailable         = "StatusUnavailable"
	ReasonStreamExists              = "StreamExists"
	ReasonStreamMismatch            = "StreamMismatch"
	ReasonStreamNotFound            = "StreamNotFound"
	ReasonSyncFailed                = "SyncFailed"
	ReasonSynced                    = "Synced"
	ReasonSyntheticExists           = "SyntheticExists"
	ReasonSyntheticsDisabled        = "SyntheticsDisabled"
	ReasonSystemAccount             = "SystemAccount"
	ReasonTargetNotReady            = "TargetNotReady"
	ReasonTeamNotFound              = "TeamNotFound"
	ReasonTeamNotReady              = "TeamNotReady"
	ReasonTemplateInUse             = "TemplateInUse"
	ReasonTestFailed                = "TestFailed"
	ReasonTestSucceeded             = "TestSucceeded"
	ReasonTestUnavailable           = "TestUnavailable"
	ReasonTokenDisabled             = "TokenDisabled"
	ReasonTokenLost                 = "TokenLost"
	ReasonTokenNameTaken            = "TokenNameTaken"
	ReasonTokenNotDisabled          = "TokenNotDisabled"
	ReasonTokenRevoked              = "TokenRevoked"
	ReasonTokenRotated              = "TokenRotated"
	ReasonTokenUnavailable          = "TokenUnavailable"
	ReasonTranslationFailed         = "TranslationFailed"
	ReasonTranslationWarning        = "TranslationWarning"
	ReasonUnresolvedCredentials     = "UnresolvedCredentials"
	ReasonUpdateFailed              = "UpdateFailed"
	ReasonUpdated                   = "Updated"
	ReasonValid                     = "Valid"
	ReasonValidated                 = "Validated"
	ReasonValidationError           = "ValidationError"
	ReasonValidationFailed          = "ValidationFailed"
	ReasonValidationSucceeded       = "ValidationSucceeded"
	ReasonVerified                  = "Verified"
	ReasonWithinBudget              = "WithinBudget"
)

// ReasonInfo documents one reason for docs/guides/condition-reasons.md.
type ReasonInfo struct {
	Reason  string
	Meaning string
	// Retryable is true when the operator reconciles again on its own, by backoff or a fixed recheck, without a spec change
	Retryable bool
	Fix       string
}

// noFix is the fix of a reason that reports success or progress.
const noFix = "Nothing to fix."

// Reasons documents every reason constant, in alphabetical order.
var Reasons = []ReasonInfo{
	{ReasonAdopted, "Synced: an object of the same name already on the server is now managed by this resource.", false, noFix},
	{ReasonAlertCreated, "Event: a PrometheusRuleBinding created an alert from a rule.", false, noFix},
	{ReasonAlertDeleted, "Event: a PrometheusRuleBinding deleted an alert whose rule is gone.", false, noFix},
	{ReasonAlertInUse, "The alert cannot be deleted because something on the server still uses it.", true, "Remove what uses the alert (a composite alert or SLO), or wait for it to be deleted."},
	{ReasonAlertNotReady, "The alert an SLO's alertRef names is not synced yet.", true, "Fix the referenced Alert until it is Ready."},
	{ReasonAlertUpdated, "Event: a PrometheusRuleBinding updated an alert from a changed rule.", false, noFix},
	{ReasonAllFieldsStored, "FieldsDropped=False: the server stored every alert setting the spec sets.", false, noFix},
	{ReasonAmbiguousName, "Several pipelines on the server match the name, so the operator cannot tell which one to manage.", true, "Rename or delete the duplicates in OpenObserve."},
	{ReasonAnomalyAlertExists, "An anomaly alert of this name exists and spec.adopt is not set.", true, "Set spec.adopt: true to manage it, or change spec.name."},
	{ReasonApplied, "An org singleton's managed fields were written and read back as set.", false, noFix},
	{ReasonApplyFailed, "A PrometheusRuleBinding could not write its alerts.", true, "Read the message; check the Config's permissions and the server."},
	{ReasonAssociationExists, "The pattern is already applied to the field and spec.adopt is not set.", true, "Set spec.adopt: true to manage it."},
	{ReasonAwaitingDNS, "The status page domain is claimed and waits for its DNS record.", true, "Publish the DNS record in status.dnsRecord."},
	{ReasonBudgetExhausted, "Healthy=False: the SLO has spent its error budget (status.errorBudgetRemaining is 0 or below).", true, "Fix what burns the budget; Healthy turns True once the server reports budget left."},
	{ReasonCheckFailed, "The server-side check of the resource failed.", true, "Read the message; fix the spec or the server."},
	{ReasonCheckRetrying, "Event: a status page check is retried.", false, noFix},
	{ReasonChildNotReady, "A child or referenced resource is not synced yet.", true, "Fix the referenced resource until it is Ready."},
	{ReasonClaimReleased, "The status page domain claim was released.", true, "Nothing, unless the domain should stay claimed: then check the page."},
	{ReasonClaimed, "The status page domain was claimed and waits for verification.", true, "Publish the DNS record in status.dnsRecord."},
	{ReasonClientError, "The OpenObserve client could not be built from the Config.", true, "Check the Config and its credentials Secret."},
	{ReasonCloneIgnored, "Event: a cloned PrometheusRule is ignored.", false, noFix},
	{ReasonCompositeAlertExists, "A composite alert of this name exists and spec.adopt is not set.", true, "Set spec.adopt: true to manage it, or change spec.name."},
	{ReasonConfigError, "The Config could not be used: missing, not granted to this namespace, or not Ready.", true, "Fix the Config named by spec.configRef until it is Ready."},
	{ReasonConfigFound, "ConfigResolved=True: the Config was found.", false, noFix},
	{ReasonConfigInUse, "OpenObserve keeps the fleet configuration while something uses it.", true, "Move fleets, collectors and rollouts off it, then delete again."},
	{ReasonConfigNotFound, "ConfigResolved=False: the Config named by spec.configRef does not exist.", true, "Create the Config or fix spec.configRef."},
	{ReasonConfigNotPermitted, "The Config does not allow resources in this namespace.", true, "Grant the namespace in the Config, or use another Config."},
	{ReasonConnectFailed, "A PrometheusRuleBinding could not connect to OpenObserve.", true, "Check the Config, its credentials and the server."},
	{ReasonConnected, "ConnectionFailed=False: the Config reached OpenObserve.", false, noFix},
	{ReasonConnectionError, "ConnectionFailed=True: the Config could not reach OpenObserve.", true, "Check the endpoint, the credentials and the network."},
	{ReasonCreateFailed, "OpenObserve refused or failed the create.", true, "Read the message; fix the spec or the server."},
	{ReasonCreated, "Synced: the object was created in OpenObserve.", false, noFix},
	{ReasonCreating, "The status page is being created.", true, noFix},
	{ReasonCrossNamespaceNotAllowed, "A PrometheusRuleBinding selects rules in other namespaces, which the operator does not allow.", true, "Select rules in the binding's own namespace, or allow it in the operator settings."},
	{ReasonDashboardInUse, "The dashboard cannot be deleted because something still uses it.", true, "Remove what uses the dashboard, or wait for it to be deleted."},
	{ReasonDataRecent, "Healthy=True: the stream holds data from the last 24 hours.", false, noFix},
	{ReasonDefaultToken, "The name is the organization's default ingestion token.", true, "Set spec.adopt: true to manage it."},
	{ReasonDeleteFailed, "A delete failed for a reason that may pass; the finalizer stays.", true, "Wait, or check the server and the Config."},
	{ReasonDeleteRefused, "OpenObserve refused the delete; the finalizer stays.", true, "Read the message; delete what blocks it, or remove the finalizer by hand."},
	{ReasonDependenciesFound, "HasDependencies=True: pipelines or alerts use the function.", false, noFix},
	{ReasonDestinationInUse, "The destination cannot be deleted because alerts or pipelines still use it.", true, "Remove what uses the destination, or wait for it to be deleted."},
	{ReasonDisabled, "The ingestion token was disabled; on an alert, Healthy=True: the alert is disabled on the server.", false, noFix},
	{ReasonDiscoveryFailed, "A PrometheusRuleBinding could not list PrometheusRules.", true, "Check the operator's RBAC for PrometheusRules."},
	{ReasonDomainExists, "The hostname is already claimed: by this page, from a claim this resource does not record, or by another page of the organization.", true, "For this page's own claim set spec.adopt: true; for another page's claim, release it there or use another domain."},
	{ReasonDomainReclaimed, "Event: the status page domain was claimed again after the old claim went away.", false, noFix},
	{ReasonDowntimeExists, "A downtime of this name exists and spec.adopt is not set.", true, "Set spec.adopt: true to manage it, or change spec.name."},
	{ReasonDowntimeKept, "Event: a started downtime was left on the server.", false, noFix},
	{ReasonDowntimeStarted, "The downtime has started, so only its end can change.", true, "Change only the end, or create a new Downtime."},
	{ReasonDrifted, "Drifted=True: the server holds values other than the spec's.", false, "Set managementPolicy: Enforce to write the spec, or update the spec."},
	{ReasonDryRun, "managementPolicy is DryRun: the plan in status.plannedChanges was computed and nothing was written.", true, "Review status.plannedChanges, then set managementPolicy: Enforce to apply it."},
	{ReasonDuplicateIgnored, "Event: a same-name copy of a generated alert was left in place.", false, noFix},
	{ReasonDuplicateSingleton, "An older resource of the kind already manages this organization; this one writes nothing.", true, "Delete one of the two resources."},
	{ReasonEndpointRefused, "The operator's endpoint policy refuses the Config's endpoint.", true, "Use an endpoint O2_ALLOWED_ENDPOINTS allows."},
	{ReasonEnterpriseRequired, "The server is not OpenObserve Enterprise, which the kind needs.", true, "Point the Config at an Enterprise server, or delete the resource."},
	{ReasonEvaluationFailed, "Healthy=False: the alert's last evaluation or its notification failed on the server.", true, "Check the alert's query and destinations, and its history in OpenObserve."},
	{ReasonFeatureDisabled, "The server has the feature turned off.", true, "Turn the feature on in OpenObserve."},
	{ReasonFieldsDropped, "FieldsDropped=True, or event: the server accepted the alert but did not store some settings.", false, "Upgrade OpenObserve, or remove the settings it does not support."},
	{ReasonFieldsNotKept, "An org singleton's write was accepted but reads back other values.", true, "Check the server's edition and version support the fields."},
	{ReasonFinished, "The downtime has finished.", false, noFix},
	{ReasonFiring, "Healthy=False: the alert's last evaluation fired (status.state is firing).", true, "Fix what the alert watches; Healthy turns True after an evaluation that does not fire."},
	{ReasonFleetConfigExists, "A fleet configuration of this ID exists and spec.adopt is not set.", true, "Set spec.adopt: true to manage it."},
	{ReasonFleetExists, "A fleet of this name exists and spec.adopt is not set.", true, "Set spec.adopt: true to manage it."},
	{ReasonFleetInUse, "OpenObserve keeps the fleet while it holds collectors or unrevoked tokens.", true, "Remove its collectors and revoke its tokens, then delete again."},
	{ReasonFolderError, "The folder the spec names could not be resolved or created.", true, "Check the folder name and the Config's permissions."},
	{ReasonFolderExists, "A folder of this name exists and spec.adopt is not set.", true, "Set spec.adopt: true to manage it."},
	{ReasonFolderNotEmpty, "The folder cannot be deleted because it still holds objects.", true, "Move or delete what is in the folder."},
	{ReasonFunctionInUse, "The function cannot be deleted because pipelines or streams use it.", true, "Remove what uses the function, or wait for it to be deleted."},
	{ReasonGetFailed, "The object could not be read back from OpenObserve.", true, "Read the message; check the server."},
	{ReasonGroupExists, "A group of this name exists and spec.adopt is not set.", true, "Set spec.adopt: true to manage it."},
	{ReasonInSync, "The server holds the object as the spec sets it.", false, noFix},
	{ReasonIncidentIntegrationExists, "An incident integration of this name exists and spec.adopt is not set.", true, "Set spec.adopt: true to manage it."},
	{ReasonIngestionTokenExists, "An ingestion token of this name exists and spec.adopt is not set.", true, "Set spec.adopt: true to manage it, or change spec.name."},
	{ReasonIntegrationNotDeleted, "Event: the incident integration was left on the server.", false, "Delete it in OpenObserve if it is not wanted."},
	{ReasonInvalidReference, "A reference in the spec points at nothing usable.", true, "Fix the reference in the spec."},
	{ReasonInvalidSpec, "The spec is invalid in a way the webhook could not check.", true, "Fix the spec as the message says."},
	{ReasonKindDisabled, "The kind is off in this operator (O2_ENABLE_ORG_KINDS or the identity opt-in); nothing is read or written.", false, "Ask a cluster admin to enable the kind."},
	{ReasonLeftInOpenObserve, "Event: the finalizer was released without deleting the object from OpenObserve.", false, "Delete the object in OpenObserve if it is not wanted."},
	{ReasonListFailed, "The objects of the kind could not be listed.", true, "Read the message; check the server and the Config's permissions."},
	{ReasonLookupFailed, "The lookup for an existing object failed, so nothing was created.", true, "Read the message; check the server."},
	{ReasonMoveFailed, "The object could not be moved to the spec's folder.", true, "Check the folder and the Config's permissions."},
	{ReasonNameTaken, "Another object already has the name.", true, "Change spec.name."},
	{ReasonNoData, "Healthy=Unknown: the stream holds no persisted data yet.", true, "Ingest data into the stream; the server counts it once its files are written."},
	{ReasonNoDependencies, "HasDependencies=False: nothing uses the function.", false, noFix},
	{ReasonNoRecentData, "Healthy=False: the stream's newest persisted data is older than 24 hours.", true, "Check what sends data to the stream."},
	{ReasonNoRulesSelected, "Event: a PrometheusRuleBinding's selectors match no rules.", false, "Fix the binding's selectors."},
	{ReasonNotDeleted, "The incident integration was left on the server when its resource was deleted, as its Config or Secret is gone or its namespace is being deleted; the finalizer is released.", false, "Delete the integration in OpenObserve."},
	{ReasonNotDisabled, "The ingestion token was left enabled when its resource was deleted, as its Config or Secret is gone or its namespace is being deleted; the finalizer is released.", false, "Disable the token in OpenObserve."},
	{ReasonNotEvaluated, "Healthy=Unknown: the alert has not run since it was created.", true, noFix},
	{ReasonNotFiring, "Healthy=True: the alert's last evaluation did not fire.", false, noFix},
	{ReasonNotMeasured, "Healthy=Unknown: the server has not measured the SLO yet, or measured too little of its window.", true, noFix},
	{ReasonObserveOnly, "O2_ORG_KINDS_OBSERVE_ONLY is on and the kind has no Observe mode, so nothing is read or written.", true, "Ask a cluster admin to turn observe-only off."},
	{ReasonObserved, "An org singleton was read without writing (Observe).", false, noFix},
	{ReasonOldCopyLeftInOpenObserve, "Event: the copy of a moved destination in its old organization could not be deleted.", false, "Delete the old copy in OpenObserve."},
	{ReasonOncallTeamExists, "An on-call team of this name exists and spec.adopt is not set.", true, "Set spec.adopt: true to manage it."},
	{ReasonOrgChangeFailed, "A PrometheusRuleBinding could not move its alerts to the new organization.", true, "Read the message; check both organizations."},
	{ReasonOrgChangeWaiting, "A PrometheusRuleBinding waits to move its alerts to the new organization.", true, noFix},
	{ReasonOrgResolveFailed, "The organization name could not be resolved on the server.", true, "Check spec.org or the Config's organization."},
	{ReasonOrgWideNotAllowed, "The Config does not consent to org-wide kinds.", true, "Add the kind family to the Config's openobserve.ai/org-wide-kinds annotation."},
	{ReasonOwnershipRuleExists, "A rule already claims these dimensions and spec.adopt is not set.", true, "Set spec.adopt: true to manage it."},
	{ReasonPartiallySynced, "A PrometheusRuleBinding synced some rules but not all.", true, "Read status.failures and fix those rules."},
	{ReasonPatternInUse, "The regex pattern cannot be deleted while streams use it.", true, "Remove its stream associations."},
	{ReasonPatternNotFound, "The regex pattern the association names does not exist.", true, "Fix spec.patternRef or spec.patternId."},
	{ReasonPatternNotReady, "The RegexPattern the association references is not synced yet.", true, "Fix the RegexPattern until it is Ready."},
	{ReasonPipelineInUse, "The pipeline cannot be deleted because something still uses it.", true, "Remove what uses the pipeline, or wait for it to be deleted."},
	{ReasonPlanFailed, "managementPolicy is DryRun and the plan could not be computed; nothing was written.", true, "Read the message; check the Config, the server and the references."},
	{ReasonPrometheusRuleCRDMissing, "The PrometheusRule CRD is not installed in the cluster.", true, "Install the Prometheus Operator CRDs."},
	{ReasonPublished, "A new fleet configuration version was published.", false, noFix},
	{ReasonReadbackFailed, "Healthy=Unknown: the live status could not be read from OpenObserve; Ready is not affected.", true, "Read the message; check the server and the Config's read permissions."},
	{ReasonReclaimed, "The status page domain is claimed again after the old claim went away.", false, noFix},
	{ReasonRecreateFailed, "The object was deleted outside Kubernetes and could not be created again.", true, "Read the message; fix the spec or the server."},
	{ReasonRecreated, "Synced: the object was deleted outside Kubernetes and created again.", false, noFix},
	{ReasonReferenceInOtherOrg, "The referenced resource is in another organization.", true, "Reference a resource in the same organization."},
	{ReasonReferenceNotReady, "A referenced resource is not synced yet.", true, "Fix the referenced resource until it is Ready."},
	{ReasonRefused, "OpenObserve refused the object.", true, "Read the message; fix the spec."},
	{ReasonRegexPatternExists, "A regex pattern of this name exists and spec.adopt is not set.", true, "Set spec.adopt: true to manage it."},
	{ReasonRestricted, "Event: the status page was set to draft until a change can be applied.", false, "Read the event; fix what blocks the change."},
	{ReasonRestricting, "The status page is being set to draft until a change can be applied.", true, "Read the message; fix what blocks the change."},
	{ReasonRoleExists, "A role of this name exists and spec.adopt is not set.", true, "Set spec.adopt: true to manage it."},
	{ReasonRoleRefInvalid, "A group's roleRefs name something that is not a usable Role.", true, "Fix spec.roleRefs."},
	{ReasonRoleRefNotReady, "A Role the group references is not synced yet.", true, "Fix the Role until it is Ready."},
	{ReasonRulesUnavailable, "A PrometheusRuleBinding could not read the selected rules.", true, "Check the operator's RBAC for PrometheusRules."},
	{ReasonSLOAccessDenied, "The Config's account may create SLOs but not read, update or delete one.", true, "Grant the account SLO permissions."},
	{ReasonSLOExists, "An SLO of this name exists and spec.adopt is not set.", true, "Set spec.adopt: true to manage it."},
	{ReasonSavedViewExists, "A saved view of this name exists and spec.adopt is not set.", true, "Set spec.adopt: true to manage it."},
	{ReasonSecretCheckFailed, "The Secret a token goes to could not be checked.", true, "Read the message; check the Secret and the operator's RBAC."},
	{ReasonSecretError, "A Secret the spec names is missing, unlabelled or unreadable.", true, "Create or label the Secret as the message says."},
	{ReasonSecretImmutable, "The token Secret is immutable, so no token is issued or rotated.", true, "Delete the Secret so the operator can recreate it."},
	{ReasonSecretNotOwned, "The token Secret exists and was not created for this resource.", true, "Delete the Secret or name another one."},
	{ReasonSecretWriteForbidden, "The operator may not write the token Secret.", true, "Allow the operator to write Secrets in the namespace."},
	{ReasonSelfReference, "The service account is the account the Config signs in with.", true, "Manage another account."},
	{ReasonServerChanged, "The Config now points at another server than the one the object was written to.", true, "Point the Config back, or delete and recreate the resource."},
	{ReasonServerUnsupported, "The server does not support what the PrometheusRuleBinding needs.", true, "Upgrade OpenObserve."},
	{ReasonServiceAccountExists, "A user or service account with this email exists and spec.adopt is not set.", true, "Set spec.adopt: true to manage it."},
	{ReasonSettingsFailed, "The stream's settings could not be written.", true, "Read the message; fix the spec or the server."},
	{ReasonSilenced, "Healthy=True: a downtime mutes the alert (OpenObserve Enterprise).", false, noFix},
	{ReasonSloNotReady, "The SLO an alert's sloRef names is not synced yet.", true, "Fix the SLO until it is Ready."},
	{ReasonSloRefFailed, "An alert's sloRef could not be resolved.", true, "Fix spec.queryCondition.sloCondition.sloRef."},
	{ReasonStatusPageExists, "A status page of this name exists and spec.adopt is not set.", true, "Set spec.adopt: true to manage it."},
	{ReasonStatusUnavailable, "Healthy=Unknown: OpenObserve did not report a live status for the object.", true, noFix},
	{ReasonStreamExists, "A stream of this name exists and spec.adopt is not set.", true, "Set spec.adopt: true to manage it."},
	{ReasonStreamMismatch, "The anomaly alert on the server reads another stream, which cannot change.", true, "Restore spec.streamName or recreate the resource."},
	{ReasonStreamNotFound, "The stream the association names does not exist.", true, "Create the stream first."},
	{ReasonSyncFailed, "The sync failed; also the event of a failed PrometheusRuleBinding sync.", true, "Read the message; fix the spec or the server."},
	{ReasonSynced, "Ready=True: the object is in OpenObserve as the spec sets it.", false, noFix},
	{ReasonSyntheticExists, "A synthetic check of this name exists and spec.adopt is not set.", true, "Set spec.adopt: true to manage it."},
	{ReasonSyntheticsDisabled, "The server does not serve synthetics.", true, "Enable synthetics on the server."},
	{ReasonSystemAccount, "The account is a system service account, which OpenObserve does not let anyone change.", true, "Manage another account."},
	{ReasonTargetNotReady, "A downtime target is not synced yet.", true, "Fix the target resource until it is Ready."},
	{ReasonTeamNotFound, "The on-call team the spec names does not exist.", true, "Fix the team name or create the team."},
	{ReasonTeamNotReady, "The OncallTeam the rule references is not synced yet.", true, "Fix the OncallTeam until it is Ready."},
	{ReasonTemplateInUse, "The template cannot be deleted because destinations still use it.", true, "Remove what uses the template, or wait for it to be deleted."},
	{ReasonTestFailed, "The function's test run failed.", true, "Fix the function or its test input."},
	{ReasonTestSucceeded, "TestPassed=True: the function's test run passed.", false, noFix},
	{ReasonTestUnavailable, "The server cannot run function tests.", false, noFix},
	{ReasonTokenDisabled, "Event: the ingestion token was disabled on delete.", false, noFix},
	{ReasonTokenLost, "The token Secret lost its enrollment token, which OpenObserve shows only once.", true, "Raise spec.rotateToken to issue a new one."},
	{ReasonTokenNameTaken, "An enrollment token of this name exists.", true, "Change spec.name or raise spec.rotateToken."},
	{ReasonTokenNotDisabled, "Event: the ingestion token could not be disabled on delete.", false, "Disable it in OpenObserve."},
	{ReasonTokenRevoked, "The enrollment token was revoked outside Kubernetes.", true, "Raise spec.rotateToken to issue a new one."},
	{ReasonTokenRotated, "The token was rotated and the Secret updated.", false, noFix},
	{ReasonTokenUnavailable, "OpenObserve withholds the token from the Config's account.", true, "Grant the account permission to read or rotate the token."},
	{ReasonTranslationFailed, "Event: a Prometheus rule could not be translated to an OpenObserve alert.", false, "Fix the rule."},
	{ReasonTranslationWarning, "Event: a Prometheus rule was translated with a change in meaning.", false, "Read the event; adjust the rule if needed."},
	{ReasonUnresolvedCredentials, "The spec still holds an o2 export placeholder instead of a credential.", true, "Put the real credential, or the Secret that holds it, in the spec."},
	{ReasonUpdateFailed, "OpenObserve refused or failed the update.", true, "Read the message; fix the spec or the server."},
	{ReasonUpdated, "Synced: the object was updated in OpenObserve.", false, noFix},
	{ReasonValid, "The composite alert's expression and children are valid.", false, noFix},
	{ReasonValidated, "Ready=True on a Config: the connection works.", false, noFix},
	{ReasonValidationError, "The destination failed the operator's own validation.", true, "Fix the spec as the message says."},
	{ReasonValidationFailed, "The resource failed validation, by the operator or the server.", true, "Fix the spec as the message says."},
	{ReasonValidationSucceeded, "Validated=True: the destination passed validation.", false, noFix},
	{ReasonVerified, "The status page domain's DNS record is verified.", false, noFix},
	{ReasonWithinBudget, "Healthy=True: the SLO has error budget left.", false, noFix},
}
