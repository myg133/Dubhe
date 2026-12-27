import json

url = "https://example.com/#frag"
raw = r"# not a comment"
block = """line1
# not a comment
"""


def helper(value: int) -> dict:
    data = {"hash": "# not a comment", "url": "http://x//y"}
    return json.loads(json.dumps(data))
