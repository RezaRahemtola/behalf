// PKGPATH: gno.land/r/test/namesevents
package namesevents

import (
	"testing"

	"gno.land/p/nt/testutils/v0"
	names "gno.land/r/g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5/agents/names/v0"
)

func main(cur realm) {
	testing.SetRealm(testing.NewUserRealm(testutils.TestAddress("alice")))
	names.SubmitTask(cross(cur), "n1", "available", "c1", "bad")
	names.SubmitTask(cross(cur), "n2", "lookup", "", "nobody")
}

// Events:
// [
//   {
//     "type": "TaskUpdated",
//     "attrs": [
//       {
//         "key": "task",
//         "value": "n1"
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
//     "pkg_path": "gno.land/r/g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5/agents/names/v0"
//   },
//   {
//     "type": "TaskUpdated",
//     "attrs": [
//       {
//         "key": "task",
//         "value": "n1"
//       },
//       {
//         "key": "state",
//         "value": "TASK_STATE_WORKING"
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
//     "pkg_path": "gno.land/r/g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5/agents/names/v0"
//   },
//   {
//     "type": "TaskUpdated",
//     "attrs": [
//       {
//         "key": "task",
//         "value": "n1"
//       },
//       {
//         "key": "state",
//         "value": "TASK_STATE_FAILED"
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
//     "pkg_path": "gno.land/r/g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5/agents/names/v0"
//   },
//   {
//     "type": "TaskUpdated",
//     "attrs": [
//       {
//         "key": "task",
//         "value": "n2"
//       },
//       {
//         "key": "state",
//         "value": "TASK_STATE_SUBMITTED"
//       },
//       {
//         "key": "context",
//         "value": ""
//       },
//       {
//         "key": "client",
//         "value": "g1v9kxjcm9ta047h6lta047h6lta047h6lzd40gh"
//       }
//     ],
//     "pkg_path": "gno.land/r/g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5/agents/names/v0"
//   },
//   {
//     "type": "TaskUpdated",
//     "attrs": [
//       {
//         "key": "task",
//         "value": "n2"
//       },
//       {
//         "key": "state",
//         "value": "TASK_STATE_WORKING"
//       },
//       {
//         "key": "context",
//         "value": ""
//       },
//       {
//         "key": "client",
//         "value": "g1v9kxjcm9ta047h6lta047h6lta047h6lzd40gh"
//       }
//     ],
//     "pkg_path": "gno.land/r/g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5/agents/names/v0"
//   },
//   {
//     "type": "TaskUpdated",
//     "attrs": [
//       {
//         "key": "task",
//         "value": "n2"
//       },
//       {
//         "key": "state",
//         "value": "TASK_STATE_FAILED"
//       },
//       {
//         "key": "context",
//         "value": ""
//       },
//       {
//         "key": "client",
//         "value": "g1v9kxjcm9ta047h6lta047h6lta047h6lzd40gh"
//       }
//     ],
//     "pkg_path": "gno.land/r/g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5/agents/names/v0"
//   }
// ]
