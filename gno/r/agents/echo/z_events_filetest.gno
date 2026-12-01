// PKGPATH: gno.land/r/test/echoevents
package echoevents

import (
	"testing"

	"gno.land/p/nt/testutils/v0"
	echo "gno.land/r/g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5/agents/echo/v0"
)

func main(cur realm) {
	testing.SetRealm(testing.NewUserRealm(testutils.TestAddress("alice")))
	echo.SubmitTask(cross(cur), "e1", "echo", "c1", "input more")
	echo.SubmitTask(cross(cur), "e1", "echo", "c1", "done")
	echo.SubmitTask(cross(cur), "e2", "echo", "", "artifact-file x")
	echo.SubmitTask(cross(cur), "e3", "echo", "", "input")
	echo.CancelTask(cross(cur), "e1") // completed: refused, no event
	echo.CancelTask(cross(cur), "e3")
	println(echo.Reply("hi"))
}

// Output:
// hi

// Events:
// [
//   {
//     "type": "TaskUpdated",
//     "attrs": [
//       {
//         "key": "task",
//         "value": "e1"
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
//     "pkg_path": "gno.land/r/g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5/agents/echo/v0"
//   },
//   {
//     "type": "TaskUpdated",
//     "attrs": [
//       {
//         "key": "task",
//         "value": "e1"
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
//     "pkg_path": "gno.land/r/g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5/agents/echo/v0"
//   },
//   {
//     "type": "TaskUpdated",
//     "attrs": [
//       {
//         "key": "task",
//         "value": "e1"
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
//     "pkg_path": "gno.land/r/g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5/agents/echo/v0"
//   },
//   {
//     "type": "TaskUpdated",
//     "attrs": [
//       {
//         "key": "task",
//         "value": "e1"
//       },
//       {
//         "key": "state",
//         "value": "TASK_STATE_COMPLETED"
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
//     "pkg_path": "gno.land/r/g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5/agents/echo/v0"
//   },
//   {
//     "type": "TaskUpdated",
//     "attrs": [
//       {
//         "key": "task",
//         "value": "e2"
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
//     "pkg_path": "gno.land/r/g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5/agents/echo/v0"
//   },
//   {
//     "type": "TaskUpdated",
//     "attrs": [
//       {
//         "key": "task",
//         "value": "e2"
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
//     "pkg_path": "gno.land/r/g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5/agents/echo/v0"
//   },
//   {
//     "type": "TaskUpdated",
//     "attrs": [
//       {
//         "key": "task",
//         "value": "e2"
//       },
//       {
//         "key": "state",
//         "value": "TASK_STATE_COMPLETED"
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
//     "pkg_path": "gno.land/r/g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5/agents/echo/v0"
//   },
//   {
//     "type": "TaskUpdated",
//     "attrs": [
//       {
//         "key": "task",
//         "value": "e3"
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
//     "pkg_path": "gno.land/r/g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5/agents/echo/v0"
//   },
//   {
//     "type": "TaskUpdated",
//     "attrs": [
//       {
//         "key": "task",
//         "value": "e3"
//       },
//       {
//         "key": "state",
//         "value": "TASK_STATE_INPUT_REQUIRED"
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
//     "pkg_path": "gno.land/r/g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5/agents/echo/v0"
//   },
//   {
//     "type": "TaskUpdated",
//     "attrs": [
//       {
//         "key": "task",
//         "value": "e3"
//       },
//       {
//         "key": "state",
//         "value": "TASK_STATE_CANCELED"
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
//     "pkg_path": "gno.land/r/g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5/agents/echo/v0"
//   }
// ]
