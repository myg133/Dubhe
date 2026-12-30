package orchestration

func (a *Activities) refreshTaskFederation(task *TaskState) {
	if task == nil || a == nil || a.State == nil || task.Federation != nil {
		return
	}
	if fresh, ok, err := a.State.GetTask(task.TaskID); err == nil && ok && fresh != nil {
		task.Federation = fresh.Federation
	}
}
