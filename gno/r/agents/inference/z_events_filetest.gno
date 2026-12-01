// PKGPATH: gno.land/r/test/inferenceevents
package inferenceevents

import (
	"testing"

	"gno.land/p/nt/testutils/v0"
	inference "gno.land/r/g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5/agents/inference/v0"
)

func main(cur realm) {
	testing.SetRealm(testing.NewUserRealm(testutils.TestAddress("alice")))
	inference.SubmitTask(cross(cur), "i1", "infer", "c1", "hello")
	inference.CancelTask(cross(cur), "i1")
}

// Events:
// [
//   {
//     "type": "TaskUpdated",
//     "attrs": [
//       {
//         "key": "task",
//         "value": "i1"
//       },
//       {
//         "key": "state",
//         "value": "TASK_STATE_SUBMITTED"
//       },
//       {
//         "key": "context",
//         "value": "c1"
//       },
//       {
//         "key": "client",
//         "value": "g1v9kxjcm9ta047h6lta047h6lta047h6lzd40gh"
//       }
//     ],
//     "pkg_path": "gno.land/r/g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5/agents/inference/v0"
//   },
//   {
//     "type": "TaskUpdated",
//     "attrs": [
//       {
//         "key": "task",
//         "value": "i1"
//       },
//       {
//         "key": "state",
//         "value": "TASK_STATE_INPUT_REQUIRED"
//       },
//       {
//         "key": "context",
//         "value": "c1"
//       },
//       {
//         "key": "client",
//         "value": "g1v9kxjcm9ta047h6lta047h6lta047h6lzd40gh"
//       }
//     ],
//     "pkg_path": "gno.land/r/g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5/agents/inference/v0"
//   },
//   {
//     "type": "TaskUpdated",
//     "attrs": [
//       {
//         "key": "task",
//         "value": "i1"
//       },
//       {
//         "key": "state",
//         "value": "TASK_STATE_CANCELED"
//       },
//       {
//         "key": "context",
//         "value": "c1"
//       },
//       {
//         "key": "client",
//         "value": "g1v9kxjcm9ta047h6lta047h6lta047h6lzd40gh"
//       }
//     ],
//     "pkg_path": "gno.land/r/g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5/agents/inference/v0"
//   }
// ]
