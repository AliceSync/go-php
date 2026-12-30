<?php
declare(strict_types=1);

// Both runtimes prepare identical arrays before starting the timer.
function batch_inputs(): array {
    $fields = ["  id ", "\tParis\n", " 中 文 ", "raw"];
    $paths = [" aa/bb/cc ", " north/1 ", "a///b", " text "];
    $ints = $names = $labels = $rows = [];
    for ($i = 0; $i < 128; ++$i) {
        $ints[] = $i;
        $names[] = $fields[$i % 4];
        $labels[] = $paths[$i % 4];
        $rows[] = ['sku' => $i % 80, 'net' => $i * 11, 'qty' => $i + 1];
    }
    return [$ints, $names, $labels, $rows];
}

function batch_map($v) {
    return array_sum(array_map(static fn($x) => $x * 3 + 1, $v));
}

function batch_reduce($v) {
    return array_reduce($v, static fn($a, $b) => $a + $b, 0);
}

function batch_filters($v) {
    return array_sum(array_filter($v, static fn($x) => $x % 2));
}

function batch_sum($v) {
    return array_sum($v);
}

function batch_range($v) {
    return array_sum(array_reverse(array_slice($v, 16, 64)));
}

function batch_fields($v) {
    $s = 0;
    foreach ($v as $name) {
        $s += strlen(trim(string: $name));
    }
    return $s;
}

function batch_labels($v) {
    $s = 0;
    foreach ($v as $n) {
        $s += strlen(sprintf("SKU-%04d:%s", $n, number_format($n * 12, 2, '.', '')));
    }
    return $s;
}

function batch_text($v) {
    $s = 0;
    foreach ($v as $path) {
        $s += strlen(implode(":", explode("/", trim($path))));
    }
    return $s;
}

function batch_columns($v) {
    $prices = array_column($v, "net", "sku");
    return array_sum($prices) + array_key_first($prices) - array_key_last($prices);
}

// Return real, observable strings. The driver validates every byte.
function batch_export($paths) {
    $lines = [];
    foreach ($paths as $i => $path) {
        $lines[] = sprintf("%03d:%s", $i + 1, implode(".", explode("/", trim($path))));
    }
    return implode("\n", $lines);
}

function batch_invoice($rows) {
    $items = array_filter($rows, static fn($row) => $row['qty'] % 2 === 0);
    return json_encode(array_values(array_map(static fn($row) => [
        'id' => $row['sku'],
        'price' => number_format($row['net'] / 100, 2, '.', ''),
        'qty' => $row['qty'],
    ], $items)), JSON_THROW_ON_ERROR);
}
