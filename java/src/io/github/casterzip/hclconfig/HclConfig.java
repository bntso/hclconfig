package io.github.casterzip.hclconfig;

import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Path;
import java.util.concurrent.ExecutionException;
import java.util.concurrent.FutureTask;

public final class HclConfig {
    private HclConfig() {}
    public record Options(Path executable, String encryptionKey) {
        @Override public String toString() { return "HclConfig.Options"; }
    }

    public enum Format {
        JSON("json"), YAML("yaml"), PROPERTIES("properties");

        private final String argument;

        Format(String argument) {
            this.argument = argument;
        }
    }

    public static String read(Path path) throws IOException {
        return read(path, Format.JSON);
    }

    public static String read(Path path, Format format) throws IOException {
        return read(path, format, new Options(null, null));
    }

    public static String read(Path path, Format format, Options options) throws IOException {
        Path exe = options.executable() == null ? NativeHelper.install() : options.executable();
        var builder = new ProcessBuilder(exe.toAbsolutePath().toString(), "read", "--format", format.argument,
                path.toAbsolutePath().toString());
        if (options.encryptionKey() != null) builder.environment().put("HCLCONFIG_KEY", options.encryptionKey());
        Process child = builder.start();
        try (var stdout = child.getInputStream(); var stderr = child.getErrorStream()) {
            var diagnostic = new FutureTask<>(stderr::readAllBytes);
            new Thread(diagnostic, "hclconfig-stderr").start();
            byte[] data = stdout.readAllBytes();
            int status = child.waitFor();
            byte[] errors = diagnostic.get();
            if (status != 0) throw new IOException(new String(errors, StandardCharsets.UTF_8).strip());
            return new String(data, StandardCharsets.UTF_8);
        } catch (InterruptedException e) {
            Thread.currentThread().interrupt();
            throw new IOException("Interrupted while reading " + path);
        } catch (ExecutionException e) {
            throw new IOException("Cannot read helper diagnostic for " + path);
        } finally {
            child.destroyForcibly();
        }
    }

}
