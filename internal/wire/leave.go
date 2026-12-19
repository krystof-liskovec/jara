package wire

// MethodMachineLeave has the control plane revoke the machine that sends it,
// as jara cp machines revoke would (machine → CP, no params; answers {}).
// The control plane then ends the link. `jara leave` sends it.
const MethodMachineLeave = "machine.leave"
