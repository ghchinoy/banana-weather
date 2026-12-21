import 'dart:convert';
import 'dart:io';
import 'dart:typed_data';

import 'package:flutter_test/flutter_test.dart';

Directory _frontendRoot() {
  final cwd = Directory.current;
  if (File('${cwd.path}/pubspec.yaml').existsSync()) {
    return cwd;
  }
  final nested = Directory('${cwd.path}/frontend');
  if (File('${nested.path}/pubspec.yaml').existsSync()) {
    return nested;
  }
  throw StateError('Unable to locate frontend directory from ${cwd.path}');
}

({int width, int height}) _readPngDimensions(Uint8List bytes) {
  const pngSignature = <int>[0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A];
  if (bytes.length < 24) {
    throw const FormatException('PNG file too short');
  }
  for (int i = 0; i < pngSignature.length; i++) {
    if (bytes[i] != pngSignature[i]) {
      throw const FormatException('Invalid PNG signature');
    }
  }
  final chunkType = ascii.decode(bytes.sublist(12, 16));
  if (chunkType != 'IHDR') {
    throw FormatException('Expected IHDR chunk, found $chunkType');
  }
  final data = ByteData.sublistView(bytes);
  final width = data.getUint32(16, Endian.big);
  final height = data.getUint32(20, Endian.big);
  return (width: width, height: height);
}

({int width, int height}) _readWebpDimensions(Uint8List bytes) {
  if (bytes.length < 30 ||
      ascii.decode(bytes.sublist(0, 4)) != 'RIFF' ||
      ascii.decode(bytes.sublist(8, 12)) != 'WEBP') {
    throw const FormatException('Invalid WebP header');
  }

  final chunkType = ascii.decode(bytes.sublist(12, 16));
  if (chunkType == 'VP8 ') {
    // Lossy VP8 bitstream: 3-byte frame tag + 3-byte start code (9D 01 2A)
    if (bytes[23] != 0x9D || bytes[24] != 0x01 || bytes[25] != 0x2A) {
      throw const FormatException('Invalid VP8 start code');
    }
    final data = ByteData.sublistView(bytes);
    final width = data.getUint16(26, Endian.little) & 0x3FFF;
    final height = data.getUint16(28, Endian.little) & 0x3FFF;
    return (width: width, height: height);
  }
  if (chunkType == 'VP8L') {
    final bits = ByteData.sublistView(bytes).getUint32(21, Endian.little);
    final width = (bits & 0x3FFF) + 1;
    final height = ((bits >> 14) & 0x3FFF) + 1;
    return (width: width, height: height);
  }
  if (chunkType == 'VP8X') {
    final width = (bytes[24] | (bytes[25] << 8) | (bytes[26] << 16)) + 1;
    final height = (bytes[27] | (bytes[28] << 8) | (bytes[29] << 16)) + 1;
    return (width: width, height: height);
  }

  throw FormatException('Unsupported WebP chunk type: $chunkType');
}

void main() {
  final root = _frontendRoot();

  group('Static image assets optimization', () {
    test('placeholder_vertical.webp is compact WebP at 768x1376 and old PNG is removed', () {
      final oldPng = File('${root.path}/assets/images/placeholder_vertical.png');
      expect(oldPng.existsSync(), isFalse,
          reason: 'Legacy 1.1 MB placeholder_vertical.png must not be bundled.');

      final webpFile =
          File('${root.path}/assets/images/placeholder_vertical.webp');
      expect(webpFile.existsSync(), isTrue);

      final bytes = webpFile.readAsBytesSync();
      expect(bytes.length, lessThan(100 * 1024),
          reason: 'placeholder_vertical.webp should stay well under 100 KB.');

      final dims = _readWebpDimensions(bytes);
      expect(dims.width, 768);
      expect(dims.height, 1376);
    });

    test('manifest.json icons exist as PNGs matching their declared dimensions', () {
      final manifestFile = File('${root.path}/web/manifest.json');
      expect(manifestFile.existsSync(), isTrue);

      final manifest =
          json.decode(manifestFile.readAsStringSync()) as Map<String, dynamic>;
      final icons = (manifest['icons'] as List<dynamic>)
          .cast<Map<String, dynamic>>();
      expect(icons, isNotEmpty);

      for (final icon in icons) {
        final src = icon['src'] as String;
        final sizes = icon['sizes'] as String;
        final type = icon['type'] as String;
        expect(type, 'image/png');

        final parts = sizes.split('x');
        expect(parts.length, 2, reason: 'Invalid sizes format: $sizes');
        final expectedWidth = int.parse(parts[0]);
        final expectedHeight = int.parse(parts[1]);

        final iconFile = File('${root.path}/web/$src');
        expect(iconFile.existsSync(), isTrue,
            reason: 'Manifest icon $src does not exist.');

        final dims = _readPngDimensions(iconFile.readAsBytesSync());
        expect(dims.width, expectedWidth,
            reason: '$src width should match manifest sizes $sizes');
        expect(dims.height, expectedHeight,
            reason: '$src height should match manifest sizes $sizes');
      }
    });

    test('web/icons/ contains no .bak files or unreferenced files', () {
      final manifest = json.decode(
        File('${root.path}/web/manifest.json').readAsStringSync(),
      ) as Map<String, dynamic>;
      final referencedIcons = <String>{
        for (final icon in (manifest['icons'] as List<dynamic>))
          (icon as Map<String, dynamic>)['src'] as String,
      };

      final indexHtml = File('${root.path}/web/index.html').readAsStringSync();
      for (final match in RegExp(r'icons/[A-Za-z0-9._-]+').allMatches(indexHtml)) {
        referencedIcons.add(match.group(0)!);
      }

      final iconsDir = Directory('${root.path}/web/icons');
      expect(iconsDir.existsSync(), isTrue);

      final actualFiles = iconsDir
          .listSync()
          .whereType<File>()
          .map((file) => file.uri.pathSegments.last)
          .toList()
        ..sort();

      for (final fileName in actualFiles) {
        expect(fileName.endsWith('.bak'), isFalse,
            reason: 'Backup file $fileName should not be in web/icons/.');
        expect(
          referencedIcons.contains('icons/$fileName'),
          isTrue,
          reason: 'Unreferenced icon file web/icons/$fileName found.',
        );
      }
    });
  });
}
