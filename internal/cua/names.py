# 앞에 있는 창에서 이름이 있고 보이는 것들을 접근성 기능(AT-SPI)으로 읽는다. names.go 가 띄운다.
# 한 줄에 {"pid": 123} 을 받으면 한 줄로 {"frames": [...], "items": [...]} 를 돌려준다.
# 자리는 그 창의 왼쪽 위에서 잰 값이다(WINDOW). 화면 기준 값은 Wayland 에서 맞지 않는다.
# 창 목록을 알 수 없는 데스크톱(X11 등)에서는 {"pid": 0} 을 받아, 켜진(ACTIVE) 창을 화면 기준 자리로 읽는다.
import json
import sys
import time

try:
    import gi

    gi.require_version("Atspi", "2.0")
    from gi.repository import Atspi
except Exception:
    Atspi = None

MAX_ITEMS = 3000
MAX_DEPTH = 40
TIME_LIMIT = 1.2


def walk(node, frame, depth, items, deadline, coords):
    if depth > MAX_DEPTH or len(items) >= MAX_ITEMS or time.monotonic() > deadline:
        return
    try:
        states = node.get_state_set()
        if not states.contains(Atspi.StateType.SHOWING):
            return
        name = (node.get_name() or "").strip()
        if name and states.contains(Atspi.StateType.VISIBLE):
            e = node.get_extents(coords)
            if e.width > 0 and e.height > 0 and -100000 < e.x < 100000 and -100000 < e.y < 100000:
                items.append({"name": name[:200], "role": node.get_role_name(), "frame": frame,
                              "x": e.x, "y": e.y, "w": e.width, "h": e.height})
        count = min(node.get_child_count(), 5000)
    except Exception:
        return
    for i in range(count):
        try:
            child = node.get_child_at_index(i)
        except Exception:
            continue
        if child is not None:
            walk(child, frame, depth + 1, items, deadline, coords)


def read(pid):
    desktop = Atspi.get_desktop(0)
    frames, items = [], []
    deadline = time.monotonic() + TIME_LIMIT
    need = Atspi.StateType.SHOWING if pid else Atspi.StateType.ACTIVE
    coords = Atspi.CoordType.WINDOW if pid else Atspi.CoordType.SCREEN
    for i in range(desktop.get_child_count()):
        app = desktop.get_child_at_index(i)
        try:
            if app is None or (pid and app.get_process_id() != pid):
                continue
            count = app.get_child_count()
        except Exception:
            continue
        for j in range(count):
            try:
                top = app.get_child_at_index(j)
                if top is None or not top.get_state_set().contains(need):
                    continue
                e = top.get_extents(coords)
                frames.append({"name": (top.get_name() or "").strip(), "role": top.get_role_name(),
                               "w": e.width, "h": e.height})
            except Exception:
                continue
            walk(top, len(frames) - 1, 0, items, deadline, coords)
    return {"frames": frames, "items": items, "partial": time.monotonic() > deadline or len(items) >= MAX_ITEMS}


for line in sys.stdin:
    try:
        if Atspi is None:
            out = {"error": "no_atspi"}
        else:
            out = read(int(json.loads(line)["pid"]))
    except Exception as err:
        out = {"error": type(err).__name__}
    sys.stdout.write(json.dumps(out) + "\n")
    sys.stdout.flush()
