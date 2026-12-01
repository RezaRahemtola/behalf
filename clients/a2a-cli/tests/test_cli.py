from a2a.types import Artifact, Message, Part, Role, Task, TaskState, TaskStatus
from google.protobuf.struct_pb2 import Struct

import cli


def approval_task() -> Task:
    meta = Struct()
    meta.update({"gno": {"skill": "approval", "amount": 3000000, "payee": "g1payee"}})
    return Task(
        id="1.pay.3",
        context_id="1",
        status=TaskStatus(
            state=TaskState.TASK_STATE_INPUT_REQUIRED,
            message=Message(
                role=Role.ROLE_AGENT, message_id="m", parts=[Part(text="awaiting approval")]
            ),
        ),
        metadata=meta,
    )


def test_describe_approval():
    assert cli.describe(approval_task()) == (
        "1.pay.3 TASK_STATE_INPUT_REQUIRED | awaiting approval | 3000000 ugnot to g1payee (grant 1)"
    )


def test_describe_artifact():
    t = Task(
        id="t",
        status=TaskStatus(state=TaskState.TASK_STATE_COMPLETED),
        artifacts=[Artifact(artifact_id="a", parts=[Part(text="test1 -> g1x")])],
    )
    assert cli.describe(t) == "t TASK_STATE_COMPLETED | artifact: test1 -> g1x"


def test_parser_watch():
    a = cli.parser().parse_args(
        ["--token", "x" * 16, "watch", "1.p.1", "--until", "TASK_STATE_COMPLETED"]
    )
    assert (a.cmd, a.task, a.until) == ("watch", "1.p.1", "TASK_STATE_COMPLETED")
