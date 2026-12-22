#!/usr/bin/env python3
"""Read or change a running telemetry lab's workload."""
import argparse
import json
import time
from urllib.request import Request, urlopen

def error_percentage(value):
    try:
        percentage = float(value)
    except ValueError:
        raise argparse.ArgumentTypeError("error percentage must be a number") from None
    if not 0 <= percentage <= 100:
        raise argparse.ArgumentTypeError("error percentage must be between 0 and 100")
    return percentage


parser = argparse.ArgumentParser(description=__doc__)
parser.add_argument("--url", default="http://127.0.0.1:18080/config")
parser.add_argument("--rps", type=int)
parser.add_argument("--error-percent", type=error_percentage, help="worker failure percentage, accepts decimals")
parser.add_argument("--min-delay-ms", type=int)
parser.add_argument("--max-delay-ms", type=int)
parser.add_argument("--log-every", type=int)
parser.add_argument("--duration", type=int, help="seconds before restoring the previous workload")
args = parser.parse_args()
if args.duration is not None and args.duration <= 0:
    parser.error("--duration must be positive")

def config(settings=None):
    request = Request(args.url)
    if settings is not None:
        request = Request(args.url, json.dumps(settings).encode(), method="PUT",
                          headers={"Content-Type": "application/json"})
    with urlopen(request, timeout=5) as response:
        return json.load(response)

original = config()
changes = {key: value for key, value in vars(args).items()
           if key in original and value is not None}
if changes:
    print(json.dumps(config(original | changes), indent=2))
else:
    print(json.dumps(original, indent=2))
if changes and args.duration is not None:
    try:
        time.sleep(args.duration)
    except KeyboardInterrupt:
        pass
    finally:
        print("Restored workload")
        print(json.dumps(config(original), indent=2))
