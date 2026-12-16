#!/usr/bin/env python3
"""Upgrade an existing TrainingRun installation; never create cloud resources.
Requires administrator kubeconfigs. Stops both old orchestration writers before
changing RBAC/images; all Execute Runs must already be suspended.
"""
import argparse, datetime, json, pathlib, subprocess, time


def main():
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument('--namespace', required=True)
    p.add_argument('--mgmt-kubeconfig', required=True)
    p.add_argument('--karmada-kubeconfig', required=True)
    p.add_argument('--member-kubeconfig', action='append', default=[], help='name=path')
    p.add_argument('--member-namespace', default='hybridspot-system')
    p.add_argument('--digests', required=True)
    p.add_argument('--output', required=True)
    p.add_argument('--repository', default='docker.io/jeongseungjun/hybrid-spot-vm-system')
    a = p.parse_args()
    out = pathlib.Path(a.output); out.mkdir(parents=True, exist_ok=True)
    cfg = {'mgmt': a.mgmt_kubeconfig, 'karmada': a.karmada_kubeconfig}
    cfg.update(dict(x.split('=', 1) for x in a.member_kubeconfig))
    def call(c, *args):
        r = subprocess.run(['kubectl', '--kubeconfig='+cfg[c], *args, '--request-timeout=30s'], text=True, capture_output=True)
        if r.returncode: raise RuntimeError(f'{c} {args[0]}: {r.stderr[:1500]}')
        return r.stdout
    def get(c, kind, name=None, ns=None):
        return json.loads(call(c, 'get', kind, *([] if name is None else [name]), '-n', ns or a.namespace, '-o', 'json'))
    def save(name, obj): (out/(name+'.json')).write_text(json.dumps(obj, indent=2)+'\n')
    components = ['training-run-controller', 'training-capacity-controller', 'training-transition-controller', 'training-run-checkpoint-coordinator', 'public-cloud-vm-collector', 'training-runtime-controller', 'training-execution-gate', 'spot-watcher']
    images = {}
    for component in components:
        digest = (pathlib.Path(a.digests)/(component+'.digest')).read_text().strip()
        assert digest.startswith('sha256:') and len(digest) == 71, component
        images[component] = a.repository+'@'+digest
    runs = get('karmada', 'trainingruns')['items']
    assert all(r['spec'].get('suspend') or r['spec'].get('mode') != 'Execute' for r in runs), 'Suspend Execute Runs before upgrade'
    save('runs_before', runs)
    names = {c:c for c in components[:4]}; names['framework-risk-collector']='public-cloud-vm-collector'
    deployments = {n:get('mgmt','deployment',n) for n in names}
    save('management_before', deployments)
    role = get('karmada','role','training-transition-controller'); save('transition_role_before',role)
    # No v7 Run actuator may overlap the v8 Transition actuator.
    for n in ['training-run-controller','training-transition-controller']:
        call('mgmt','scale','deployment/'+n,'-n',a.namespace,'--replicas=0')
    for n in ['training-run-controller','training-transition-controller']:
        end = time.monotonic() + 180
        while json.loads(call('mgmt','get','pods','-n',a.namespace,'-l','app='+n,'-o','json'))['items']:
            if time.monotonic() >= end: raise RuntimeError('Old orchestration pods still present: '+n)
            time.sleep(2)
    extra = [
        {'apiGroups':['training.dcnlab.com'],'resources':['trainingcapacities'],'verbs':['get','list','watch','patch','update']},
        {'apiGroups':['training.dcnlab.com'],'resources':['trainingruntimes'],'verbs':['get','list','watch','create','patch','update']},
        {'apiGroups':['training.dcnlab.com'],'resources':['trainingruns/status'],'verbs':['get','patch','update']},
        {'apiGroups':['policy.karmada.io'],'resources':['overridepolicies'],'verbs':['get','list','watch','create','patch','update']},
    ]
    rules = role['rules'] + [r for r in extra if r not in role['rules']]
    call('karmada','patch','role','training-transition-controller','-n',a.namespace,'--type=json','-p',json.dumps([
        {'op':'test','path':'/metadata/uid','value':role['metadata']['uid']},
        {'op':'test','path':'/metadata/resourceVersion','value':role['metadata']['resourceVersion']},
        {'op':'replace','path':'/rules','value':rules}]))
    for n, component in names.items():
        d=deployments[n]; containers=d['spec']['template']['spec']['containers']; assert len(containers)==1
        container={'name':containers[0]['name'],'image':images[component]}
        if n=='training-run-controller': container['env']=[{'name':'TRAINING_GATE_IMAGE','value':images['training-execution-gate']}]
        patch={'spec':{'replicas':d['spec'].get('replicas',1),'template':{'metadata':{'annotations':{'training.dcnlab.com/release':'v8.0'}},'spec':{'containers':[container]}}}}
        call('mgmt','patch','deployment',n,'-n',a.namespace,'--type=strategic','-p',json.dumps(patch))
    for n in names:
        call('mgmt','rollout','status','deployment/'+n,'-n',a.namespace,'--timeout=180s')
        save(n+'_after',get('mgmt','deployment',n)); print(n+' Available',flush=True)
    for c in cfg:
        if c in ['mgmt','karmada']: continue
        for kind,component in [('deployment','training-runtime-controller'),('daemonset','spot-watcher')]:
            raw=call(c,'get',kind,component,'-n',a.member_namespace,'-o','json','--ignore-not-found')
            if not raw.strip():
                if component=='training-runtime-controller':raise RuntimeError(c+' runtime deployment missing')
                continue
            obj=json.loads(raw);save(c+'_'+component+'_before',obj)
            containers=obj['spec']['template']['spec']['containers'];assert len(containers)==1
            patch={'spec':{'template':{'metadata':{'annotations':{'training.dcnlab.com/release':'v8.0'}},'spec':{'containers':[{'name':containers[0]['name'],'image':images[component]}]}}}}
            call(c,'patch',kind,component,'-n',a.member_namespace,'--type=strategic','-p',json.dumps(patch))
            call(c,'rollout','status',kind+'/'+component,'-n',a.member_namespace,'--timeout=180s')
            save(c+'_'+component+'_after',get(c,kind,component,a.member_namespace))
    save('deployment_verified',{'at':datetime.datetime.now(datetime.timezone.utc).isoformat(),'images':images,'namespace':a.namespace,'createdGPU':False})

if __name__=='__main__': main()
