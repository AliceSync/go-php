<?php
declare(strict_types=1);

require_once './workloads.php';
require_once './extended.php';
require_once './general.php';
require_once './representative.php';
require_once './validation.php';
require_once './mixed.php';

// Additional data for correctness only. Both runtimes construct each
// fixture using this source. Include signs, repeated keys and field order.
function variedData(int $seed): array {
    $values = $rows = [];
    for ($i = 0; $i < 1024; ++$i) {
        $values[] = (($i * (5 + $seed * 2) + 79 * $seed) % 307) - 125;
    }
    $zones = ['north', 'west', 'south', 'east', 'outer'];
    $codes = ['red', 'green', '08', 'stone', 'tea', 'chair', 'pig', '11'];
    $regions = [5, 13];
    for ($i = 0; $i < 128; ++$i) {
        $regions[] = (($seed + $i * 17) % 31);
        $g = $zones[($seed + $i) % 5];
        $code = $codes[($seed + $i * 13) % 8];
        $qty = ($i * 23 + $seed) % 16;
        $net = 3 + ($i * 71 + $seed * 7) % 73;
        $live = ($seed + $i * 41) % 3 !== 0;
        $spec = ['base' => $net + 7];
        if ($i % 4 == 2) $spec['rebate'] = 9;
        $rows[] = ($seed + $i) % 5
            ? ['id'=>$i,'group'=>$g,'unit'=>$net,'price'=>$net,'qty'=>$qty,'active'=>$live,
               'code'=>$code,'live'=>$live,'spec'=>$spec,'net'=>$net,'paid'=>!$live,'mass'=>$net,'cm'=>$qty]
            : ['qty'=>$qty,'active'=>$live,'group'=>$g,'code'=>$code,'price'=>$net,'unit'=>$net,
               'live'=>$live,'spec'=>$spec,'id'=>$i,'paid'=>!$live,'mass'=>$net,'cm'=>$qty,'net'=>$net];
    }

    return [
        sum10000(), sort256(), stream256(),
        rangeSum($seed * 17 - 36), transformSum($seed * 13), totalItems($values),
        orderedItems($values), mapItems($values), totalStream(7 * $seed), bills($values),
        branchSum($values), labels($seed * 3), price(17 * $seed - 6),
        fibonacci($seed % 17), invoice($rows), smoothing($values), lookupScore($values),
        groupSort($values), bitScore($values),
        groupedTotals($rows), applyPolicy($rows), rankedRows($rows), textReport($rows),
        tierCharge(13 * $seed), adjustBins($values), regionCounts($regions), peakWindow($values),
        sortParcels($rows), dispatchCost($rows),
        postage(23 * $seed), stockRange($values), dayPrices($values), cashTrace($values),
        orderValue($rows), stockTags($rows), sortLabels($rows), partialBasket($rows),
    ];
}
