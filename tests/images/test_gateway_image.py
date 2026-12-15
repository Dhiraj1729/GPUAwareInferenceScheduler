import hashlib
import importlib.util
import io
import json
from pathlib import Path
import struct
import tarfile
import tempfile
import unittest


spec = importlib.util.spec_from_file_location("gateway_image", Path(__file__).resolve().parents[2] / "scripts/gateway-image.py")
image = importlib.util.module_from_spec(spec)
spec.loader.exec_module(image)


def fixture(arch="arm64"):
    # Tiny ELF header fixture for archive-format tests, never a runtime image.
    data = bytearray(64)
    data[:6] = b"\x7fELF\x02\x01"
    struct.pack_into("<H", data, 18, {"arm64": 183, "amd64": 62}[arch])
    return bytes(data)


class GatewayImageTests(unittest.TestCase):
    def test_archive_config_digests_filesystem_and_reproducibility(self):
        with tempfile.TemporaryDirectory() as directory:
            for arch in ["arm64", "amd64"]:
                first, second = Path(directory) / (arch + ".tar"), Path(directory) / (arch + "-repeat.tar")
                metadata = image.build_archive(fixture(arch), arch, "test", first)
                repeated = image.build_archive(fixture(arch), arch, "test", second)
                self.assertEqual(first.read_bytes(), second.read_bytes())
                self.assertEqual(metadata["image_id"], repeated["image_id"])
                self.assertFalse(metadata["runtime_validated"])
                self.assertEqual(metadata["archive_sha256"], "sha256:" + hashlib.sha256(first.read_bytes()).hexdigest())
                image.verify_archive(first)
                with tarfile.open(first, "r:") as archive:
                    index = json.load(archive.extractfile("index.json"))
                    self.assertEqual(index["manifests"][0]["platform"], {"os": "linux", "architecture": arch})
                    compatibility = json.load(archive.extractfile("manifest.json"))[0]
                    self.assertEqual(compatibility["RepoTags"], ["gpu-aware-inference-scheduler/inference-gateway:test"])
                    config = json.load(archive.extractfile(compatibility["Config"]))
                    self.assertEqual(config["config"]["User"], "65532:65532")
                    self.assertEqual(config["config"]["Entrypoint"], ["/inference-gateway"])
                    self.assertNotIn("Env", config["config"])
                    with tarfile.open(fileobj=io.BytesIO(archive.extractfile(compatibility["Layers"][0]).read()), mode="r:") as layer:
                        self.assertEqual(layer.getnames(), ["inference-gateway"])
                        self.assertEqual(layer.getmember("inference-gateway").mode, 0o555)

    def test_invalid_executable_architecture_tag_and_dynamic_interpreter(self):
        with tempfile.TemporaryDirectory() as directory:
            output = Path(directory) / "bad.tar"
            for data, arch, tag in [(b"not ELF", "arm64", "test"), (fixture("amd64"), "arm64", "test"), (fixture(), "s390x", "test"), (fixture(), "arm64", "bad/tag"), (fixture(), "arm64", "")]:
                with self.assertRaises(ValueError):
                    image.build_archive(data, arch, tag, output)
            dynamic = bytearray(fixture() + bytes(56))
            struct.pack_into("<Q", dynamic, 32, 64)
            struct.pack_into("<HH", dynamic, 54, 56, 1)
            struct.pack_into("<I", dynamic, 64, 3)
            with self.assertRaisesRegex(ValueError, "static"):
                image.validate_binary(dynamic, "arm64")

    def test_corrupted_blob_rejected(self):
        with tempfile.TemporaryDirectory() as directory:
            original, damaged = Path(directory) / "original.tar", Path(directory) / "damaged.tar"
            image.build_archive(fixture(), "arm64", "test", original)
            changed = False
            with tarfile.open(original, "r:") as source, tarfile.open(damaged, "w") as target:
                for member in source:
                    if not member.isfile():
                        target.addfile(member)
                        continue
                    data = source.extractfile(member).read()
                    if member.name.startswith("blobs/sha256/") and not changed:
                        data += b"corruption"
                        changed = True
                    member.size = len(data)
                    target.addfile(member, io.BytesIO(data))
            with self.assertRaises(ValueError):
                image.verify_archive(damaged)

    def test_import_requires_normalized_containerd_name(self):
        # Docker can list a short-name import yet fail to inspect/save it by tag.
        with tempfile.TemporaryDirectory() as directory:
            original, damaged = Path(directory) / "original.tar", Path(directory) / "damaged.tar"
            image.build_archive(fixture(), "arm64", "test", original)
            with tarfile.open(original, "r:") as source:
                index = json.load(source.extractfile("index.json"))
            expected = "docker.io/gpu-aware-inference-scheduler/inference-gateway:test"
            self.assertEqual(index["manifests"][0]["annotations"]["io.containerd.image.name"], expected)
            for name in [None, expected.removeprefix("docker.io/"), expected + "-wrong"]:
                with self.subTest(name=name):
                    with tarfile.open(original, "r:") as source, tarfile.open(damaged, "w") as target:
                        for member in source:
                            if not member.isfile():
                                target.addfile(member)
                                continue
                            data = source.extractfile(member).read()
                            if member.name == "index.json":
                                changed = json.loads(data)
                                annotations = changed["manifests"][0]["annotations"]
                                if name is None:
                                    del annotations["io.containerd.image.name"]
                                else:
                                    annotations["io.containerd.image.name"] = name
                                data = image.json_bytes(changed)
                            member.size = len(data)
                            target.addfile(member, io.BytesIO(data))
                    with self.assertRaisesRegex(ValueError, "normalized containerd image name"):
                        image.verify_archive(damaged)


if __name__ == "__main__":
    unittest.main()
