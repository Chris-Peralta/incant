#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
"""A client of Incant in Python's standard library alone: copy it to start one.

Usage: incant_client.py GRAMMAR.json [--parse TEXT] [-- COMMAND...]

It runs COMMAND (`incant connect` unless given), which relays to Incant's
daemon, sends the grammar in GRAMMAR.json, listens with it and prints each
phrase heard. With --parse it prints what TEXT says instead, and exits.
"""
import json, subprocess, sys

args = sys.argv[1:]
command = args[args.index("--") + 1:] if "--" in args else ["incant", "connect"]
args = args[:args.index("--")] if "--" in args else args
grammar_file, parse = args[0], args[args.index("--parse") + 1] if "--parse" in args else None

incant = subprocess.Popen(command, stdin=subprocess.PIPE, stdout=subprocess.PIPE)
next_id = 0

def send(message):
    body = json.dumps(dict(message, jsonrpc="2.0")).encode()
    incant.stdin.write(b"Content-Length: %d\r\n\r\n" % len(body) + body)
    incant.stdin.flush()

def receive():
    length = 0
    while (line := incant.stdout.readline().strip()):  # headers end at an empty line
        if line.lower().startswith(b"content-length:"):
            length = int(line.split(b":")[1])
    if not length:
        sys.exit("incant exited")
    return json.loads(incant.stdout.read(length))

def request(method, params):
    """Send a request and return its result; what comes before the reply is handled."""
    global next_id
    next_id += 1
    send({"id": next_id, "method": method, "params": params})
    while True:
        message = receive()
        if message.get("id") == next_id and "method" not in message:
            if "error" in message:
                sys.exit(f"{method}: {message['error']['message']}")
            return message.get("result")
        handle(message)

def handle(message):
    """A phrase, which we answer once its commands ran, or a notification."""
    method, params = message.get("method"), message.get("params") or {}
    if method == "phrase":
        for spoken in params["commands"]:
            command = spoken["command"]
            print(f"{spoken['words']!r}: {command['id']} {json.dumps(command['values'])}", flush=True)
    elif method in ("state", "log"):
        print(method, json.dumps(params), file=sys.stderr, flush=True)
    if "id" in message:  # a phrase, or a ping: say it was handled
        send({"id": message["id"], "result": {"handled": True}})

request("initialize", {"protocolVersion": 5, "schemaVersion": 1, "clientName": "python-example", "answer": True})
request("setGrammar", {"name": "example", "grammar": json.load(open(grammar_file))})
request("setContext", {"grammars": ["example"]})
if parse:
    print(json.dumps(request("parse", {"text": parse})))
    sys.exit(0)
while True:
    handle(receive())
