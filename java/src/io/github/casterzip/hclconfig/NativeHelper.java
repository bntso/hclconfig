package io.github.casterzip.hclconfig;

import java.io.*;
import java.nio.channels.FileChannel;
import java.nio.charset.StandardCharsets;
import java.nio.file.*;
import java.nio.file.attribute.PosixFilePermissions;
import java.security.*;
import java.util.*;

final class NativeHelper {
    private static InputStream resource(String name) throws IOException {
        var input = NativeHelper.class.getResourceAsStream("/native/" + name);
        if (input == null) throw new IOException("Missing bundled helper resource " + name);
        return input;
    }

    private static String metadata(String name) throws IOException {
        try (var input = resource(name)) {
            return new String(input.readAllBytes(), StandardCharsets.UTF_8).strip();
        }
    }

    private static String digest(Path path) throws IOException {
        try (var input = Files.newInputStream(path)) {
            var sha = MessageDigest.getInstance("SHA-256");
            new DigestInputStream(input, sha).transferTo(OutputStream.nullOutputStream());
            return HexFormat.of().formatHex(sha.digest());
        } catch (NoSuchAlgorithmException e) {
            throw new AssertionError(e);
        }
    }

    static synchronized Path install() throws IOException {
        String os = System.getProperty("os.name").toLowerCase(Locale.ROOT);
        String system = os.startsWith("windows") ? "windows" : os.startsWith("mac") ? "darwin" : os;
        String machine = System.getProperty("os.arch");
        if (system.equals("windows")) {
            machine = System.getenv().getOrDefault("PROCESSOR_ARCHITEW6432",
                    System.getenv().getOrDefault("PROCESSOR_ARCHITECTURE", machine));
        }
        String arch = switch (machine.toLowerCase(Locale.ROOT)) {
            case "x86_64", "amd64" -> "amd64";
            case "aarch64", "arm64" -> "arm64";
            default -> "";
        };
        if (!Set.of("linux","darwin","windows").contains(system) || arch.isEmpty())
            throw new IOException("Unsupported platform " + os + "/" + machine + ". Set Options.executable.");
        String platform = system + "-" + arch;
        String filename = system.equals("windows") ? "hclconfig.exe" : "hclconfig";
        String asset = platform + "/" + filename;
        Path cache = Path.of(System.getProperty("user.home"), ".hclconfig", metadata("version"), platform);
        if (system.equals("windows")) Files.createDirectories(cache);
        else Files.createDirectories(cache, PosixFilePermissions.asFileAttribute(PosixFilePermissions.fromString("rwx------")));
        Path target = cache.resolve(filename);
        try (var channel = FileChannel.open(cache.resolve("install.lock"), StandardOpenOption.CREATE, StandardOpenOption.WRITE);
             var lock = channel.lock()) {
            String expected = metadata(asset + ".sha256");
            if (Files.isRegularFile(target, LinkOption.NOFOLLOW_LINKS) && Files.isExecutable(target)
                    && expected.equals(digest(target))) return target;
            Path temp = Files.createTempFile(cache, "helper-", ".tmp");
            try {
                try (var input = resource(asset)) {
                    Files.copy(input, temp, StandardCopyOption.REPLACE_EXISTING);
                }
                if (!expected.equals(digest(temp))) throw new IOException("Bundled helper digest mismatch");
                if (!system.equals("windows")) Files.setPosixFilePermissions(temp, PosixFilePermissions.fromString("rwx------"));
                return Files.move(temp, target, StandardCopyOption.ATOMIC_MOVE, StandardCopyOption.REPLACE_EXISTING);
            } finally {
                Files.deleteIfExists(temp);
            }
        }
    }
}
