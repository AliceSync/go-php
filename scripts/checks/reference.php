<?php
function encode_result($v){
 if ($v===null) return 'n;';
 if (is_bool($v)) return 'b'.(int)$v.';';
 if (is_int($v)) return 'i'.$v.';';
 if (is_float($v)) return 'f'.(is_nan($v)?'NAN':bin2hex(pack("E",$v))).';';
 if (is_string($v)) return 's'.bin2hex($v).';';
 if (is_object($v)) return 'o'.get_class($v).';';
 $s='[';
 foreach ($v as $k=>$value) $s.=encode_result($k).encode_result($value);
 return $s.']';
}
error_reporting(0);
ob_start();
try {
 $encoded=encode_result(include __DIR__.'/script.php');
} catch (Throwable $ex) {
 $encoded='!'.get_class($ex);
}
$out=ob_get_clean();
echo json_encode([$encoded,bin2hex($out)]);
