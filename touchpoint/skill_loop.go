package touchpoint

import (
	"agentos/anchor/loopcheck"
	"agentos/shared/anchorloop"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

func loopManifest(mf SkillManifest) loopcheck.Manifest {
	return loopcheck.Manifest{
		ExecutionMode:    mf.ExecutionMode,
		InternalTools:    mf.InternalTools,
		BoundTools:       mf.BoundTools,
		FunctionTools:    mf.FunctionTools,
		AllowedActions:   mf.AllowedActions,
		AllowedProcesses: mf.AllowedProcesses,
		AllowedRegions:   mf.AllowedRegions,
		RegionLock:       mf.RegionLock,
		ModelRef:         mf.ModelRef,
		Sensitivity:      mf.Sensitivity,
		SideEffects:      mf.SideEffects,
	}
}

func effectiveBoundTools(mf SkillManifest) []string {
	return loopcheck.EffectiveBoundTools(loopManifest(mf))
}

func evidenceTypes(mf SkillManifest) []string {
	return loopcheck.EvidenceTypes(loopManifest(mf))
}

func boundsHint(f BoundsHintManifest) anchorloop.Bounds {
	return loopcheck.BoundsHint(f)
}

func functionToolProtos(mf SkillManifest) []*pb.FunctionTool {
	return loopcheck.FunctionToolProtos(loopManifest(mf))
}

func validateSkillLoopManifest(mf SkillManifest, dir string) error {
	return loopcheck.ValidateSkillLoopManifest(loopManifest(mf), dir)
}
