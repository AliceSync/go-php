<?php
declare(strict_types=1);

function offers(array $batch): Generator
{
    $accepted = 0;
    foreach ($batch as [$id, $size]) {
        $take = yield $id => $size;
        if ($take) ++$accepted;
    }
    return $accepted;
}

function batches(array $pages): Generator
{
    $counts = [];
    foreach ($pages as $page) {
        $counts[] = yield from offers($page);
    }
    return $counts;
}

function stream(array $data): array
{
    $free = $data['capacity'];
    $jobs = batches($data['batches']);
    $picked = [];
    while ($jobs->valid()) {
        $size = $jobs->current();
        $fits = $size <= $free;
        if ($fits) {
            $picked[] = $jobs->key();
            $free -= $size;
        }
        // send() both replies to the producer and advances the cursor.
        $jobs->send($fits);
    }
    return ['picked' => $picked, 'free' => $free, 'per_batch' => $jobs->getReturn()];
}

return stream($data);
