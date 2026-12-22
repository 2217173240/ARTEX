package agent

import "fmt"

// An auto task_scope row is derived from an asset. insert_assets writes one for
// an asset it registers and a worker launch writes one for an asset its intent
// targets. These helpers build deterministic reason strings from validated asset
// types and numeric IDs only, never from model or target text.

func insertAssetsScopeReason(assetType string, assetID, intentID int64) string {
	if intentID > 0 {
		return fmt.Sprintf("%s registered via insert_assets by worker intent #%d", autoScopeAssetRef(assetType, assetID), intentID)
	}
	return autoScopeAssetRef(assetType, assetID) + " registered by the agent via insert_assets"
}

func intentTargetScopeReason(assetType string, assetID, intentID int64) string {
	if intentID > 0 {
		return fmt.Sprintf("%s targeted by worker intent #%d", autoScopeAssetRef(assetType, assetID), intentID)
	}
	return autoScopeAssetRef(assetType, assetID) + " targeted by a worker intent"
}

func autoScopeAssetRef(assetType string, assetID int64) string {
	if assetID > 0 {
		return fmt.Sprintf("%s asset #%d", assetType, assetID)
	}
	return assetType + " asset"
}
