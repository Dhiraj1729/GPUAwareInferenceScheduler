#!/usr/bin/env python3
"""Build a static Linux gateway and a reproducible OCI/Docker image archive.

No daemon, registry, cluster, credentials, or third-party Python modules needed.
"""

import hashlib
import io
import json
import os
from pathlib import Path
import platform
import re
import struct
import subprocess
import tarfile


REPOSITORY = "gpu-aware-inference-scheduler/inference-gateway"
OCI_MANIFEST = "application/vnd.oci.image.manifest.v1+json"
OCI_CONFIG = "application/vnd.oci.image.config.v1+json"
OCI_LAYER = "application/vnd.oci.image.layer.v1.tar"


def json_bytes(value):
    return json.dumps(value, sort_keys=True, separators=(",", ":")).encode()


def digest(data):
    return "sha256:" + hashlib.sha256(data).hexdigest()


def blob_path(value):
    return "blobs/sha256/" + value.removeprefix("sha256:")


def descriptor(data, media_type):
    return {"mediaType": media_type, "digest": digest(data), "size": len(data)}


def add_file(archive, name, data, mode=0o644):
    info = tarfile.TarInfo(name)
    info.size, info.mode, info.mtime = len(data), mode, 0
    info.uid = info.gid = 0
    archive.addfile(info, io.BytesIO(data))


def validate_binary(data, arch):
    """Verify ELF64 architecture and absence of a dynamic interpreter."""
    if arch not in {"arm64", "amd64"}:
        raise ValueError("only linux/arm64 and linux/amd64 are supported")
    if len(data) < 64 or data[:6] != b"\x7fELF\x02\x01":
        raise ValueError("gateway must be a little-endian ELF64 executable")
    if struct.unpack_from("<H", data, 18)[0] != {"arm64": 183, "amd64": 62}[arch]:
        raise ValueError("ELF architecture does not match image platform")
    offset = struct.unpack_from("<Q", data, 32)[0]
    entry_size, count = struct.unpack_from("<HH", data, 54)
    if count and (entry_size < 56 or offset + count * entry_size > len(data)):
        raise ValueError("invalid ELF program headers")
    for index in range(count):
        if struct.unpack_from("<I", data, offset + index * entry_size)[0] == 3:
            raise ValueError("scratch image requires a static executable (no PT_INTERP)")


def build_archive(binary, arch, tag, destination):
    validate_binary(binary, arch)
    if not re.fullmatch(r"[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}", tag):
        raise ValueError("invalid IMAGE_TAG")
    image = REPOSITORY + ":" + tag
    layer_buffer = io.BytesIO()
    with tarfile.open(fileobj=layer_buffer, mode="w", format=tarfile.USTAR_FORMAT) as layer:
        add_file(layer, "inference-gateway", binary, 0o555)
    layer = layer_buffer.getvalue()
    config = json_bytes({
        "architecture": arch, "os": "linux", "created": "1970-01-01T00:00:00Z",
        "config": {"User": "65532:65532", "Entrypoint": ["/inference-gateway"],
                   "WorkingDir": "/", "ExposedPorts": {"8080/tcp": {}},
                   "Labels": {"org.opencontainers.image.version": tag,
                              "org.opencontainers.image.title": "CPU-only inference gateway"}},
        "rootfs": {"type": "layers", "diff_ids": [digest(layer)]},
        "history": [{"created": "1970-01-01T00:00:00Z", "created_by": "static Go gateway; CGO_ENABLED=0 GOOS=linux"}],
    })
    manifest = json_bytes({"schemaVersion": 2, "mediaType": OCI_MANIFEST,
                           "config": descriptor(config, OCI_CONFIG), "layers": [descriptor(layer, OCI_LAYER)]})
    manifest_descriptor = descriptor(manifest, OCI_MANIFEST)
    manifest_descriptor.update({"platform": {"os": "linux", "architecture": arch},
                                # Docker's containerd store resolves normalized names.
                                # Without this annotation, import can report success
                                # while leaving a short name that lookup cannot find.
                                "annotations": {"org.opencontainers.image.ref.name": image,
                                                "io.containerd.image.name": "docker.io/" + image}})
    files = {
        "oci-layout": json_bytes({"imageLayoutVersion": "1.0.0"}),
        "index.json": json_bytes({"schemaVersion": 2, "mediaType": "application/vnd.oci.image.index.v1+json", "manifests": [manifest_descriptor]}),
        blob_path(digest(config)): config,
        blob_path(digest(layer)): layer,
        blob_path(digest(manifest)): manifest,
        # OCI explicitly permits the Docker-save compatibility manifest.
        "manifest.json": json_bytes([{"Config": blob_path(digest(config)), "RepoTags": [image], "Layers": [blob_path(digest(layer))]}]),
    }
    destination = Path(destination)
    destination.parent.mkdir(parents=True, exist_ok=True)
    with tarfile.open(destination, "w", format=tarfile.USTAR_FORMAT) as archive:
        for name in ["blobs", "blobs/sha256"]:
            info = tarfile.TarInfo(name)
            info.type, info.mode, info.mtime = tarfile.DIRTYPE, 0o755, 0
            archive.addfile(info)
        for name, data in sorted(files.items()):
            add_file(archive, name, data)
    verify_archive(destination)
    return {"image": image, "platform": "linux/" + arch, "image_id": digest(config),
            "manifest_digest": digest(manifest), "binary_sha256": digest(binary),
            "archive_sha256": digest(destination.read_bytes()), "size_bytes": destination.stat().st_size,
            "archive": str(destination.resolve()), "runtime_validated": False}


def verify_archive(path):
    """Verify digest/size links and exact scratch contents without extracting."""
    with tarfile.open(path, "r:") as archive:
        def read(name):
            member = archive.getmember(name)
            if not member.isfile():
                raise ValueError("expected regular archive member: " + name)
            return archive.extractfile(member).read()

        def blob(ref):
            data = read(blob_path(ref["digest"]))
            if digest(data) != ref["digest"] or len(data) != ref["size"]:
                raise ValueError("image blob digest or size mismatch")
            return data

        if json.loads(read("oci-layout")) != {"imageLayoutVersion": "1.0.0"}:
            raise ValueError("invalid OCI layout")
        index = json.loads(read("index.json"))
        if index["schemaVersion"] != 2 or index["mediaType"] != "application/vnd.oci.image.index.v1+json" or len(index["manifests"]) != 1:
            raise ValueError("expected one platform manifest")
        ref = index["manifests"][0]
        if ref["mediaType"] != OCI_MANIFEST:
            raise ValueError("incorrect manifest media type")
        image = ref.get("annotations", {}).get("org.opencontainers.image.ref.name", "")
        if not image.startswith(REPOSITORY + ":") or not re.fullmatch(r"[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}", image[len(REPOSITORY) + 1:]):
            raise ValueError("invalid gateway image reference")
        if ref["annotations"].get("io.containerd.image.name") != "docker.io/" + image:
            raise ValueError("missing or incorrect normalized containerd image name")
        manifest = json.loads(blob(ref))
        if manifest["mediaType"] != OCI_MANIFEST or manifest["schemaVersion"] != 2 or len(manifest["layers"]) != 1:
            raise ValueError("invalid OCI image manifest")
        if manifest["config"]["mediaType"] != OCI_CONFIG or manifest["layers"][0]["mediaType"] != OCI_LAYER:
            raise ValueError("incorrect config/layer media type")
        config = json.loads(blob(manifest["config"]))
        layer = blob(manifest["layers"][0])
        if config["rootfs"] != {"type": "layers", "diff_ids": [digest(layer)]}:
            raise ValueError("rootfs DiffID mismatch")
        if config["config"]["User"] != "65532:65532" or config["config"]["Entrypoint"] != ["/inference-gateway"]:
            raise ValueError("incorrect gateway user/entrypoint")
        if ref["platform"] != {"os": config["os"], "architecture": config["architecture"]} or config["os"] != "linux":
            raise ValueError("image platform mismatch")
        with tarfile.open(fileobj=io.BytesIO(layer), mode="r:") as filesystem:
            if filesystem.getnames() != ["inference-gateway"] or filesystem.getmember("inference-gateway").mode != 0o555:
                raise ValueError("unexpected image filesystem contents")
            validate_binary(filesystem.extractfile("inference-gateway").read(), config["architecture"])
        compatibility = json.loads(read("manifest.json"))
        expected = [{"Config": blob_path(manifest["config"]["digest"]),
                     "RepoTags": [ref["annotations"]["org.opencontainers.image.ref.name"]],
                     "Layers": [blob_path(manifest["layers"][0]["digest"])]}]
        if compatibility != expected:
            raise ValueError("Docker/OCI manifests disagree")


def main():
    root = Path(__file__).resolve().parent.parent
    native = {"arm64": "arm64", "aarch64": "arm64", "x86_64": "amd64", "amd64": "amd64"}.get(platform.machine())
    target = os.environ.get("PLATFORM", "linux/" + (native or "unsupported"))
    if target not in {"linux/arm64", "linux/amd64"}:
        raise ValueError("PLATFORM must be linux/arm64 or linux/amd64")
    arch = target.split("/")[1]
    tag = os.environ.get("IMAGE_TAG", "dev")
    if arch != native and tag == "dev":
        raise ValueError("use a separate IMAGE_TAG for cross-builds")
    output = root / "work/inference-scheduler/day-09/images"
    output.mkdir(parents=True, exist_ok=True)
    binary = output / ("inference-gateway-linux-" + arch)
    environment = dict(os.environ, CGO_ENABLED="0", GOOS="linux", GOARCH=arch)
    subprocess.run([os.environ.get("GO", "go"), "build", "-trimpath", "-buildvcs=false", "-ldflags=-s -w",
                    "-o", str(binary), "./cmd/inference-gateway"], cwd=root, env=environment, check=True)
    metadata = build_archive(binary.read_bytes(), arch, tag, output / (binary.name + ".tar"))
    (output / (binary.name + ".json")).write_text(json.dumps(metadata, indent=2) + "\n")
    print(json.dumps(metadata, indent=2))


if __name__ == "__main__":
    main()
