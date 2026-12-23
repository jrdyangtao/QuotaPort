// Offline, developer-only reference generator. Redirect stdout to a private,
// ignored file; outputs include upstream reference sequences, not holdouts.
import {createHash} from 'node:crypto';
import {readFileSync} from 'node:fs';
import {resolve} from 'node:path';
import {pathToFileURL} from 'node:url';
import assert from 'node:assert/strict';

const root=resolve(process.argv[2]);
const read=file=>readFileSync(resolve(root,file),'utf8');
const digest=text=>createHash('sha256').update(text).digest('hex');
const scorer='codex-plugin/modeltrace-guard/scripts/fingerprint-core.mjs';
assert.equal(digest(read(scorer)), '41d2db86d6a9cf6b1e8a4b6e57bf334279babcd2cecfd9c4800fe3e7a8bf72f8');
const bankText=read('data/unified_bank.json');
assert.equal(digest(bankText),'bd068528a2495887a119335e6c2c30be0a2260a6f99a738ca85b84e4e742b56b');
const {analyzeGlobalOutputs,parseNumbers}=await import(pathToFileURL(resolve(root,scorer)));
const bank=JSON.parse(bankText);
const rows=['gpt','claude'].flatMap(f=>read(`data/${f}_reference.jsonl`).trim().split('\n').map(JSON.parse));
function score(outputs){
    const {accepted_model,probability,unknown_probability,runner_up_probability}=analyzeGlobalOutputs(outputs,bank,{operating_point:'strict'});
    return {accepted_model,probability,unknown_probability,runner_up_probability};
}
const cases=bank.models.map(({id})=>{
    const outputs=rows.filter(r=>r.source===id&&r.strict_valid).slice(0,3).map(r=>({text:r.text,expected_count:r.requested_count}));
    assert.equal(outputs.length,3);
    return {ID:id,Sequences:outputs.map(o=>parseNumbers(o.text)),Scores:[score(outputs),...outputs.map(o=>score([o]))]};
});
process.stdout.write(JSON.stringify(cases));
